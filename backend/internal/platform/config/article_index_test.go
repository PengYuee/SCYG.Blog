package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
)

func TestArticleIndexDefaults(t *testing.T) {
	cfg, err := config.Load(config.Options{DisableEnvironment: true})
	if err != nil {
		t.Fatal(err)
	}
	index := cfg.ArticleIndex()
	if index.Enabled() || index.Stream() != "scyg:article-index" || index.DailyAt() != "03:00" || index.PageSize() != 100 || index.PublishTimeout() != 5*time.Second {
		t.Fatalf("unexpected index defaults: %+v", index)
	}
}

func TestArticleIndexFileAndEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.yaml")
	if err := os.WriteFile(path, []byte("article_index:\n  enabled: true\n  stream: file-stream\n  daily_at: '14:20'\n  page_size: 20\n  publish_timeout: 3s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCYG_ARTICLE_INDEX_STREAM", "env-stream")
	t.Setenv("SCYG_ARTICLE_INDEX_ENABLED", "false")
	t.Setenv("SCYG_ARTICLE_INDEX_DAILY_AT", "01:30")
	t.Setenv("SCYG_ARTICLE_INDEX_PAGE_SIZE", "7")
	t.Setenv("SCYG_ARTICLE_INDEX_PUBLISH_TIMEOUT", "2s")
	cfg, err := config.Load(config.Options{File: path})
	if err != nil {
		t.Fatal(err)
	}
	index := cfg.ArticleIndex()
	if index.Enabled() || index.Stream() != "env-stream" || index.DailyAt() != "01:30" || index.PageSize() != 7 || index.PublishTimeout() != 2*time.Second {
		t.Fatalf("environment override failed: %+v", index)
	}
	file, err := config.Load(config.Options{File: path, DisableEnvironment: true})
	if err != nil {
		t.Fatal(err)
	}
	if !file.ArticleIndex().Enabled() || file.ArticleIndex().Stream() != "file-stream" || file.ArticleIndex().DailyAt() != "14:20" || file.ArticleIndex().PageSize() != 20 || file.ArticleIndex().PublishTimeout() != 3*time.Second {
		t.Fatal("file configuration did not survive disabled environment")
	}
}

func TestArticleIndexRejectsInvalidSettings(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"DAILY_AT", "3:00"}, {"DAILY_AT", "24:00"}, {"STREAM", " "}, {"PAGE_SIZE", "0"}, {"PUBLISH_TIMEOUT", "0s"},
	} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			t.Setenv("SCYG_ARTICLE_INDEX_"+tc.key, tc.value)
			if _, err := config.Load(config.Options{}); err == nil {
				t.Fatal("invalid article index setting accepted")
			}
		})
	}
}
