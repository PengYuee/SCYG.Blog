"""Locked LlamaIndex Markdown sections and token-bounded sentence fragments."""

import hashlib
import json
import re

from llama_index.core.node_parser import MarkdownNodeParser, SentenceSplitter
from llama_index.core.schema import Document, MetadataMode
from pydantic import TypeAdapter

from scyg_agent.adapters.article_index_source import ArticleIndexSource
from scyg_agent.adapters.vector_models import ArticleChunk, VectorArticle
from scyg_agent.article_index_settings import ArticleIndexSettings
from scyg_agent.config import EmbeddingSettings


def index_fingerprint(embedding: EmbeddingSettings, settings: ArticleIndexSettings) -> str:
    """Hash only model, dimensions, preprocessing and chunk compatibility settings."""
    payload = {
        "model": embedding.model,
        "dimensions": embedding.dimensions,
        "preprocessing": "markdown-sections-v2",
        "chunk_size": settings.chunk_size,
        "chunk_overlap": settings.chunk_overlap,
    }
    return hashlib.sha256(json.dumps(payload, sort_keys=True).encode()).hexdigest()


def _clean_markdown(content: str) -> tuple[str, tuple[tuple[str, str], ...]]:
    """Protect literal code before prose cleanup and the locked heading parser."""
    prefix = "SCYGCODE" + hashlib.sha256(content.encode()).hexdigest()
    while prefix in content:
        prefix += "_"
    protected: list[tuple[str, str]] = []

    def protect(code: str) -> str:
        token = f"{prefix}_{len(protected)}_"
        protected.append((token, code))
        return token

    lines: list[str] = []
    fence = ""
    block: list[str] = []
    for line in content.splitlines():
        if fence:
            block.append(line)
            closing = r" {0,3}" + re.escape(fence[0]) + "{" + str(len(fence)) + r",}[ \t]*"
            if re.fullmatch(closing, line):
                lines.append(protect("\n".join(block)))
                fence, block = "", []
        elif marker := re.match(r"^ {0,3}(`{3,}|~{3,})", line):
            fence, block = marker.group(1), [line]
        elif line.startswith(("    ", "\t")):
            lines.append(protect(line))
        else:
            lines.append(line)
    if block:
        lines.append(protect("\n".join(block)))
    # Inline spans may contain soft line breaks, but never cross a paragraph or heading.
    blocks = re.split(
        r"(\n[ \t]*\n|^ {0,3}#{1,6}[ \t][^\n]*$)", "\n".join(lines), flags=re.MULTILINE
    )
    prose = "".join(
        re.sub(
            r"(?<!`)(`+)(?!`)(.*?)(?<!`)\1(?!`)",
            lambda match: protect(match.group()),
            block,
            flags=re.DOTALL,
        )
        for block in blocks
    )
    prose = re.sub(r"!\[[^\]]*\]\([^)]*\)|!\[[^\]]*\]\[[^\]]*\]", "", prose)
    prose = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", prose)
    prose = re.sub(r"<!--.*?-->", "", prose, flags=re.DOTALL)
    cleaned = "\n".join(
        line for line in prose.splitlines() if not re.fullmatch(r"\s*(?:[-*_]\s*){3,}", line)
    )
    return cleaned.strip(), tuple(protected)


def prepare_article(
    source: ArticleIndexSource, settings: ArticleIndexSettings, fingerprint: str
) -> VectorArticle:
    """Preserve heading paths/code; title and digest contextualize every embedding."""
    parser = MarkdownNodeParser.from_defaults(include_prev_next_rel=False)
    splitter = SentenceSplitter(
        chunk_size=settings.chunk_size,
        chunk_overlap=settings.chunk_overlap,
        include_prev_next_rel=False,
    )
    body, protected = _clean_markdown(source.content)
    chunks: list[ArticleChunk] = []
    for node in parser.get_nodes_from_documents([Document(text=body)]):
        text = node.get_content(metadata_mode=MetadataMode.NONE)
        parent = TypeAdapter(str).validate_python(node.metadata.get("header_path", "/")).strip("/")
        # Later spans may contain earlier code-line tokens; expand outer spans first.
        for token, code in reversed(protected):
            text, parent = text.replace(token, code), parent.replace(token, code)
        heading = re.match(r"^#+\s+([^\n]+)", text)
        section = "/".join(part for part in (parent, heading.group(1) if heading else "") if part)
        for fragment in splitter.split_text(text):
            if fragment.strip():
                chunks.append(ArticleChunk(ordinal=len(chunks), text=fragment, section=section))
    if not chunks:
        chunks.append(
            ArticleChunk(
                ordinal=0,
                text="\n".join(part for part in (source.title, source.digest) if part.strip()),
            )
        )
    return VectorArticle(
        article_id=source.article_id,
        source_version=source.version,
        title=source.title,
        digest=source.digest,
        status=source.status,
        article_type_id=source.article_type_id,
        tag_ids=source.tag_ids,
        index_fingerprint=fingerprint,
        chunks=tuple(chunks),
    )
