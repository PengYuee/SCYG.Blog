"""Real locked Markdown/sentence parser regression checks."""

import pytest
from pydantic import SecretStr

from scyg_agent.adapters.article_index_source import ArticleIndexSource
from scyg_agent.article_index_markdown import index_fingerprint, prepare_article
from scyg_agent.article_index_settings import ArticleIndexSettings
from scyg_agent.config import EmbeddingSettings


def test_markdown_preserves_chinese_sections_and_code_without_image_noise() -> None:
    source = ArticleIndexSource(
        article_id=1,
        version=3,
        indexed_version=0,
        is_deleted=False,
        title="中文索引",
        digest="摘要语义",
        content="""# 一级
中文介绍。
## 二级
![图片](https://noise.invalid/image.png)
[正文链接](https://noise.invalid/link)
```python
# 不是标题
print('保留代码')
```""",
        status=2,
        article_type_id=9,
        tag_ids=(10, 11),
    )
    article = prepare_article(source, ArticleIndexSettings(), "fingerprint")
    combined = "\n".join(chunk.text for chunk in article.chunks)
    assert "noise.invalid" not in combined
    assert "正文链接" in combined
    assert "# 不是标题\nprint('保留代码')" in combined
    assert any(chunk.section == "一级/二级" for chunk in article.chunks)
    assert article.digest == source.digest
    assert article.tag_ids == (10, 11)


def test_empty_body_produces_meaningful_title_and_digest_chunk() -> None:
    article = prepare_article(
        ArticleIndexSource(
            article_id=1,
            version=1,
            indexed_version=0,
            is_deleted=False,
            title="只有标题",
            digest="仍有摘要",
            content="![图片](image.png)",
        ),
        ArticleIndexSettings(),
        "fingerprint",
    )
    assert len(article.chunks) == 1
    assert article.chunks[0].text == "只有标题\n仍有摘要"


def test_fingerprint_ignores_credentials_timeout_and_collection() -> None:
    embedding = EmbeddingSettings.model_validate(
        {
            "model": "model",
            "base_url": "https://provider.invalid/v1",
            "api_key": "secret",
            "dimensions": 1024,
        }
    )
    settings = ArticleIndexSettings()
    fingerprint = index_fingerprint(embedding, settings)
    assert fingerprint == index_fingerprint(
        embedding.model_copy(update={"api_key": SecretStr("other"), "timeout_seconds": 9}),
        settings.model_copy(update={"collection": "other", "process_timeout_seconds": 9}),
    )
    assert fingerprint != index_fingerprint(
        embedding, settings.model_copy(update={"chunk_size": 256})
    )


@pytest.mark.parametrize(
    "code",
    [
        "````markdown\n```python\n![literal](image.png)\n```\n````",
        "```markdown\n~~~python\n~~~\n![literal](image.png)\n```",
        "Use `![literal](image.png)` as inline code.",
        "    ![literal](image.png)\n    [literal](example.invalid)",
    ],
)
def test_code_image_syntax_survives_markdown_cleanup(code: str) -> None:
    source = ArticleIndexSource(
        article_id=1,
        version=1,
        indexed_version=0,
        is_deleted=False,
        title="Code",
        content="# Section\n" + code,
    )
    article = prepare_article(source, ArticleIndexSettings(), "fingerprint")
    combined = "\n".join(chunk.text for chunk in article.chunks)
    assert "![literal](image.png)" in combined


def test_many_protected_spans_restore_without_prefix_collisions() -> None:
    codes = [f"`![literal_{index}](image-{index}.png)`" for index in range(11)]
    source = ArticleIndexSource(
        article_id=1,
        version=1,
        indexed_version=0,
        is_deleted=False,
        title="Code",
        content="# Section\n" + "\n".join(codes),
    )
    article = prepare_article(source, ArticleIndexSettings(), "fingerprint")
    combined = "\n".join(chunk.text for chunk in article.chunks)
    assert all(code in combined for code in codes)


def test_multiline_inline_code_restores_nested_indented_content() -> None:
    source = ArticleIndexSource(
        article_id=1,
        version=1,
        indexed_version=0,
        is_deleted=False,
        title="Code",
        content="Use `first\n    ![literal](image.png)\nlast`.",
    )
    article = prepare_article(source, ArticleIndexSettings(), "fingerprint")
    combined = "\n".join(chunk.text for chunk in article.chunks)
    assert "![literal](image.png)" in combined
    assert "SCYGCODE" not in combined


@pytest.mark.parametrize("separator", ["\n\n", "\n"])
def test_unmatched_backticks_do_not_hide_a_real_heading(separator: str) -> None:
    source = ArticleIndexSource(
        article_id=1,
        version=1,
        indexed_version=0,
        is_deleted=False,
        title="Code",
        content=(
            "An unmatched ` delimiter"
            + separator
            + "# Actual heading"
            + separator
            + "Another ` delimiter"
        ),
    )
    article = prepare_article(source, ArticleIndexSettings(), "fingerprint")
    assert any(chunk.section == "Actual heading" for chunk in article.chunks)
