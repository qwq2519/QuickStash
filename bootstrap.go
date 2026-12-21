package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/egoist/mygo"

	"quickstash/internal/api"
	"quickstash/internal/config"
	"quickstash/internal/db"
	"quickstash/internal/tag"
)

// Greeter is the starter MyGo binding kept temporarily until src/main.ts
// migrates to the real React UI and internal/api services.
type Greeter struct{}

// Greet returns a greeting for name.
func (Greeter) Greet(name string) string {
	if name == "" {
		name = "stranger"
	}
	return "Hello, " + name + "! This message comes from Go."
}

// SystemInfo describes the machine the app runs on.
type SystemInfo struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	GoVersion string `json:"goVersion"`
}

// Info returns information about the system.
func (Greeter) Info() SystemInfo {
	return SystemInfo{OS: runtime.GOOS, Arch: runtime.GOARCH, GoVersion: runtime.Version()}
}

// Tick is the starter event kept temporarily alongside Greeter for src/main.ts.
var Tick = mygo.NewEvent[time.Time]("tick")

// runtimeApp owns initialized backend foundations and MyGo window lifecycle state.
type runtimeApp struct {
	ctx    context.Context
	cancel context.CancelFunc

	paths  config.Paths
	cfg    config.Config
	logger *config.Logger
	db     *db.DB
	tags   *tag.Service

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

	logger, err := config.InitLogger(config.LogOptions{
		Dir:           paths.LogsDir,
		Level:         cfg.Log.Level,
		RetentionDays: cfg.Log.RetentionDays,
		AlsoStderr:    hasInteractiveStderr(),
	})
	if err != nil {
		return nil, fmt.Errorf("init logger: %w", err)
	}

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
		_ = logger.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if schemaVer, verErr := database.SchemaVersion(ctx); verErr != nil {
		slog.Warn("failed to read database schema version", "err", verErr)
	} else {
		slog.Info("database ready", "path", paths.DBFile, "schema_version", schemaVer)
	}

	tagSvc, err := tag.NewService(ctx, database)
	if err != nil {
		slog.Error("failed to initialize tag service", "err", err)
		cancel()
		_ = database.Close()
		_ = logger.Close()
		return nil, fmt.Errorf("init tag service: %w", err)
	}
	slog.Info("tag index ready", "tag_count", len(tagSvc.ListTags()))

	return &runtimeApp{
		ctx:    ctx,
		cancel: cancel,
		paths:  paths,
		cfg:    cfg,
		logger: logger,
		db:     database,
		tags:   tagSvc,
	}, nil
}

func (a *runtimeApp) registerBindings() {
	// Greeter stays temporarily until src/main.ts migrates to the React UI.
	mygo.Bind(
		Greeter{},
		api.NewTagService(a.tags),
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
			BackgroundColor: "light-dark(#f6f7f9, #0f1115)", // matches --bg in src/style.css
			StateKey:        "main",
			URL:             "/",
		})
		a.mainWin = win
		win.OnClosed(func() {
			if a.mainWin == win {
				a.mainWin = nil
			}
		})

		// Temporary starter ticker; canceled cleanly when the window closes or app shuts down.
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-a.ctx.Done():
					return
				case t := <-ticker.C:
					if Tick.Emit(win, t) != nil {
						return
					}
				}
			}
		}()
	})
}

// Close shuts down resources in reverse startup order: cancel background workers,
// checkpoint and close SQLite, emit the final stop record, then release the log file handle.
func (a *runtimeApp) Close() error {
	if a == nil {
		return nil
	}

	var errs []error

	if a.cancel != nil {
		a.cancel()
	}

	if a.db != nil {
		if err := a.db.Close(); err != nil {
			slog.Error("failed to close database", "err", err)
			errs = append(errs, err)
		}
		a.db = nil
	}

	slog.Info("quickstash stopped", "pid", os.Getpid())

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
