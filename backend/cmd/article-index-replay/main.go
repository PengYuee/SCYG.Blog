// Command article-index-replay manually republishes pending article versions.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/PengYuee/SCYG.Blog/backend/internal/modules/content/article"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/articleindex"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/database"
	"github.com/PengYuee/SCYG.Blog/backend/migrations"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("article-index-replay", flag.ContinueOnError)
	path := flags.String("config", "", "explicit runtime YAML configuration path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("article-index-replay requires -config path and no positional arguments")
	}
	cfg, err := config.Load(config.Options{File: *path})
	if err != nil {
		return err
	}
	return execute(ctx, cfg)
}

type replayClock struct{}

func (replayClock) Now() time.Time { return time.Now().UTC() }

func execute(ctx context.Context, cfg config.Config) (result error) {
	startup, cancel := context.WithTimeout(ctx, cfg.HTTP().ShutdownTimeout())
	defer cancel()
	dbCfg := cfg.Database()
	db, err := database.New(startup, database.Options{
		Logger: slog.Default(), DSN: dbCfg.DSN().Value(), MaxOpenConns: dbCfg.MaxOpenConns(),
		MaxIdleConns: dbCfg.MaxIdleConns(), ConnMaxLifetime: dbCfg.ConnMaxLifetime(),
	})
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	var version uint
	var dirty bool
	if err := db.SQLDB().QueryRowContext(startup, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
		return errors.Join(errors.New("read article index schema failed"), database.TranslateError(err))
	}
	if dirty || version != migrations.CurrentVersion {
		return fmt.Errorf("invalid schema version=%d dirty=%t", version, dirty)
	}
	service, err := article.New(db.GORM(), article.Dependencies{Clock: replayClock{}})
	if err != nil {
		return err
	}
	publisher, err := articleindex.NewPublisher(startup, cfg.PublicSearch().RedisURL(), cfg.ArticleIndex())
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, publisher.Close()) }()
	replay, err := articleindex.NewReplay(service, publisher, cfg.ArticleIndex().PageSize())
	if err != nil {
		return err
	}
	return replay.Replay(ctx)
}
