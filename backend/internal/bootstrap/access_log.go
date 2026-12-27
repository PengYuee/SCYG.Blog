package bootstrap

import (
	"errors"
	"fmt"

	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/config"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/httpserver"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

// HTTP 是访问文件的唯一使用方。构造失败在此回收，成功后交给 App。
func (dependencies Dependencies) newHTTPWithAccessLog(cfg config.Config, options httpserver.Options) (HTTPServer, *observability.RollingFile, error) {
	var file *observability.RollingFile
	if log := cfg.LogFile(); log.Root != "" {
		file = observability.NewRollingFile(observability.FileOptions{
			Root: log.Root, MaxBytes: log.MaxBytes, MaxTotalBytes: log.MaxTotalBytes,
			MaxAge: log.MaxAge, AutoClean: log.AutoClean,
		}, options.Logger)
		logger, err := observability.AccessLogger(options.Logger, file, string(cfg.App().LogLevel()))
		if err != nil {
			return nil, nil, errors.Join(fmt.Errorf("构造访问日志器: %w", err), file.Close())
		}
		options.AccessLogger = logger
	}
	server, err := dependencies.NewHTTP(options)
	if err == nil && nilLike(server) {
		err = errors.New("HTTP 构造器返回空结果")
	}
	if err != nil && file != nil {
		return nil, nil, errors.Join(err, file.Close())
	}
	return server, file, err
}

func (app *App) closeAccessFile() error {
	if app.accessFile == nil {
		return nil
	}
	return app.accessFile.Close()
}
