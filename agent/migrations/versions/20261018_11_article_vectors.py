"""Create the fixed PGVectorStore projection independently of truth metadata."""

from alembic import op

revision = "20261018_11"
down_revision = "20261010_10"
branch_labels = None
depends_on = None


def upgrade() -> None:
    """Use the administrator-prepared vector extension; never create it as the app."""
    op.execute(
        """CREATE TABLE public.data_article_rag (
            id BIGSERIAL PRIMARY KEY,
            text VARCHAR NOT NULL,
            metadata_ JSONB,
            node_id VARCHAR,
            embedding vector(1024)
        )"""
    )
    op.execute("CREATE UNIQUE INDEX uq_article_rag_node_id ON public.data_article_rag (node_id)")
    op.execute(
        """CREATE INDEX ix_article_rag_collection_article ON public.data_article_rag
        ((metadata_->>'collection'), (metadata_->>'article_id'))"""
    )


def downgrade() -> None:
    """Drop only this derived table, leaving truth, checkpoints and the extension."""
    op.drop_table("data_article_rag", schema="public")
