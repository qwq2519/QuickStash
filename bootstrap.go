package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"

	"github.com/egoist/mygo"

	"quickstash/internal/api"
	"quickstash/internal/attachment"
	"quickstash/internal/bookmark"
	"quickstash/internal/config"
	"quickstash/internal/db"
	"quickstash/internal/fileserver"
	"quickstash/internal/tag"
)

// bookmarkFaviconUpdatedEvent pushes site favicon fetch outcomes to WebView pages.
// Declared at package level so `mygo generate` includes it in src/mygo.ts.
var bookmarkFaviconUpdatedEvent = mygo.NewEvent[bookmark.FaviconUpdatedEvent]("bookmark:faviconUpdated")

// Compile-time check ensuring attachment.Service fulfills bookmark.AttachmentHook
// without introducing cross-domain package imports.
var _ bookmark.AttachmentHook = (*attachment.Service)(nil)

// runtimeApp owns initialized backend foundations and MyGo window lifecycle state.
type runtimeApp struct {
	ctx    context.Context
	cancel context.CancelFunc

	paths       config.Paths
	cfg         config.Config
	logger      *config.Logger
	db          *db.DB
	tags        *tag.Service
	attachments *attachment.Service
	bookmarks   *bookmark.Service
	fileServer  *fileserver.Server

	mainWin *mygo.Window
}

// isBindingGenerationMode reports whether the binary was launched by `mygo generate`
// solely to emit TypeScript bindings.
func isBindingGenerationMode() bool {
	return os.Getenv("MYGO_GENERATE") != ""
}

// runBindingsGenerate registers MyGo bindings without initializing config, logs, or SQLite,
// then lets mygo.App.Run emit src/mygo.ts and exit immediately.
func runBindingsGenerate() error {
	(&runtimeApp{}).registerBindings()
	return mygo.App.Run()
}

// runApp wires backend foundations, registers MyGo bindings/window hooks, runs the
// desktop event loop, and guarantees reverse-order shutdown on exit.
func runApp() error {
	app, err := bootstrapRuntime("")
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := app.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "quickstash shutdown error: %v\n", closeErr)
		}
	}()

	app.registerBindings()
	app.configureLifecycle()

	if err := mygo.App.Run(); err != nil {
		slog.Error("mygo event loop exited with error", "err", err)
		return err
	}
	return nil
}

// bootstrapRuntime initializes config, daily file logging, and SQLite in strict dependency order.
// Kept free of MyGo GUI calls so startup and shutdown can be verified in headless unit tests.
func bootstrapRuntime(dataDirOverride string) (*runtimeApp, error) {
	paths, cfg, err := config.Bootstrap(dataDirOverride)
	if err != nil {
		return nil, fmt.Errorf("bootstrap config: %w", err)
	}

	app := &runtimeApp{
		paths: paths,
		cfg:   cfg,
	}
	ready := false
	defer func() {
		if !ready {
			_ = app.closeResources(false)
		}
	}()

	logger, err := config.InitLogger(config.LogOptions{
		Dir:           paths.LogsDir,
		Level:         cfg.Log.Level,
		RetentionDays: cfg.Log.RetentionDays,
		AlsoStderr:    hasInteractiveStderr(),
	})
	if err != nil {
		return nil, fmt.Errorf("init logger: %w", err)
	}
	app.logger = logger

	slog.Info("quickstash starting",
		"pid", os.Getpid(),
		"os", runtime.GOOS,
		"arch", runtime.GOARCH,
		"data_dir", paths.Root,
		"log_file", logger.CurrentFile(),
	)

	database, err := db.Open(paths.DBFile)
	if err != nil {
		slog.Error("failed to open database", "path", paths.DBFile, "err", err)
		return nil, fmt.Errorf("open database: %w", err)
	}
	app.db = database

	app.ctx, app.cancel = context.WithCancel(context.Background())
	if schemaVer, verErr := database.SchemaVersion(app.ctx); verErr != nil {
		slog.Warn("failed to read database schema version", "err", verErr)
	} else {
		slog.Info("database ready", "path", paths.DBFile, "schema_version", schemaVer)
	}

	tagSvc, err := tag.NewService(app.ctx, database)
	if err != nil {
		slog.Error("failed to initialize tag service", "err", err)
		return nil, fmt.Errorf("init tag service: %w", err)
	}
	app.tags = tagSvc
	slog.Info("tag index ready", "tag_count", len(tagSvc.ListTags()))

	attachmentSvc, err := attachment.NewService(database, attachment.Options{
		DataDir:  paths.Root,
		FilesDir: paths.FilesDir,
	})
	if err != nil {
		slog.Error("failed to initialize attachment service", "err", err)
		return nil, fmt.Errorf("init attachment service: %w", err)
	}
	app.attachments = attachmentSvc
	slog.Info("attachment service ready")

	fetcher := bookmark.NewHTMLFetcher(bookmark.FetcherOptions{
		IconsDir: paths.IconsDir,
	})
	bookmarkSvc, err := bookmark.NewService(database, tagSvc, bookmark.ServiceOptions{
		Attachments: attachmentSvc,
		Fetcher:     fetcher,
		IconsDir:    paths.IconsDir,
		OnFaviconUpdated: func(ev bookmark.FaviconUpdatedEvent) {
			if err := bookmarkFaviconUpdatedEvent.Broadcast(ev); err != nil {
				slog.Warn("failed to broadcast bookmark favicon event", "site_id", ev.SiteID, "err", err)
			}
		},
	})
	if err != nil {
		slog.Error("failed to initialize bookmark service", "err", err)
		return nil, fmt.Errorf("init bookmark service: %w", err)
	}
	app.bookmarks = bookmarkSvc
	slog.Info("bookmark service ready")

	fileSrv, err := fileserver.Start(fileserver.Options{
		IconsDir: paths.IconsDir,
		FilesDir: paths.FilesDir,
	})
	if err != nil {
		slog.Error("failed to start local file server", "err", err)
		return nil, fmt.Errorf("start file server: %w", err)
	}
	app.fileServer = fileSrv
	// Log only host:port; never write the session token to disk logs.
	slog.Info("file server ready", "addr", fileSrv.Addr())

	ready = true
	return app, nil
}

func (a *runtimeApp) registerBindings() {
	mygo.Bind(
		api.NewSettingsService(a.paths.ConfigFile),
		api.NewSystemService(api.SystemOptions{
			OpenExternal: mygo.Shell.OpenExternal,
			MediaBaseURL: a.fileServer.BaseURL(),
		}),
		api.NewTagService(a.tags),
		api.NewBookmarkService(a.bookmarks),
		api.NewAttachmentService(api.AttachmentOptions{
			Service: a.attachments,
			PickFiles: func() ([]string, error) {
				return mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent:   a.mainWin,
					Title:    "选择要添加的附件",
					Multiple: true,
				})
			},
			OpenPath:     mygo.Shell.OpenPath,
			ShowInFolder: mygo.Shell.ShowItemInFolder,
		}),
	)
}

func (a *runtimeApp) configureLifecycle() {
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		slog.Info("second instance activated", "args_count", len(args))
		if a.mainWin != nil && !a.mainWin.IsDestroyed() {
			a.mainWin.Show()
			a.mainWin.Restore()
			a.mainWin.Focus()
		}
	})

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "QuickStash",
			Width:           960,
			Height:          640,
			MinWidth:        480,
			MinHeight:       360,
			TitleBarStyle:   mygo.TitleBarHidden,
			TitleBarHeight:  36,
			BackgroundColor: windowBackgroundColor(a.cfg.UI),
			StateKey:        "main",
			URL:             "/",
		})
		a.mainWin = win
		win.OnClosed(func() {
			if a.mainWin == win {
				a.mainWin = nil
			}
		})
	})
}

// windowBackgroundColor aligns the native host window backdrop with the active
// flat-surface CSS tokens in src/styles/tokens.css so launch never flashes a mismatched background.
func windowBackgroundColor(ui config.UIConfig) string {
	light, dark := "#fafdfb", "#18221e" // bamboo default
	switch ui.Palette {
	case "paper":
		light, dark = "#fcfaf4", "#221f19"
	case "indigo":
		light, dark = "#ffffff", "#181c25"
	}
	switch ui.Theme {
	case "light":
		return light
	case "dark":
		return dark
	default:
		return fmt.Sprintf("light-dark(%s, %s)", light, dark)
	}
}

// Close shuts down resources in reverse startup order: cancel background workers,
// checkpoint and close SQLite, emit the final stop record, then release the log file handle.
func (a *runtimeApp) Close() error {
	return a.closeResources(true)
}

func (a *runtimeApp) closeResources(emitStopLog bool) error {
	if a == nil {
		return nil
	}

	var errs []error

	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}

	if a.fileServer != nil {
		if err := a.fileServer.Close(context.Background()); err != nil {
			slog.Error("failed to close file server", "err", err)
			errs = append(errs, err)
		}
		a.fileServer = nil
	}

	// TODO(async-task): wait for internal/task workers to drain before closing SQLite.

	if a.db != nil {
		if err := a.db.Close(); err != nil {
			slog.Error("failed to close database", "err", err)
			errs = append(errs, err)
		}
		a.db = nil
	}

	if emitStopLog && a.logger != nil {
		slog.Info("quickstash stopped", "pid", os.Getpid())
	}

	if a.logger != nil {
		if err := a.logger.Close(); err != nil {
			errs = append(errs, err)
		}
		a.logger = nil
	}

	return errors.Join(errs...)
}

// hasInteractiveStderr avoids writing to an invalid stderr handle on Windows GUI builds
// launched without an attached console window.
func hasInteractiveStderr() bool {
	info, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
