package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"dev/internal/ai"
	"dev/internal/build"
	"dev/internal/cache"
	"dev/internal/check"
	"dev/internal/curl"
	"dev/internal/custom"
	"dev/internal/db"
	"dev/internal/debug"
	"dev/internal/detector"
	"dev/internal/docker"
	"dev/internal/flow"
	"dev/internal/i18n"
	"dev/internal/install"
	"dev/internal/logs"
	"dev/internal/migrate"
	"dev/internal/port"
	"dev/internal/prepare"
	"dev/internal/prompt"
	"dev/internal/recipe"
	"dev/internal/run"
	"dev/internal/runner"
	"dev/internal/unit"
	"dev/internal/update"
	"dev/internal/version"
	"dev/internal/virus"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "dev",
	Short: "Development assistant tool",
	Long:  "A CLI tool to analyze, manage, and run development projects.",
}

var analyzeCmd = &cobra.Command{
	Use:   "analyze",
	Short: "Analyze current project",
	Run: func(cmd *cobra.Command, args []string) {
		runAnalyze()
	},
}

var cacheCmd = &cobra.Command{
	Use:   "cache",
	Short: "Clear framework cache",
	Run: func(cmd *cobra.Command, args []string) {
		runCache()
	},
}

var logsCmd = &cobra.Command{
	Use:     "logs",
	Aliases: []string{"log"},
	Short:   "Show logs and open in lnav",
	Run: func(cmd *cobra.Command, args []string) {
		runLogs()
	},
}

var runCmd = &cobra.Command{
	Use:     "run [target]",
	Aliases: []string{"start"},
	Short:   "Run the project",
	Long: `Run the project's dev server.

For Go projects target is an optional path to run: a .go file, a package
directory or an import path. Without target the main package is detected
automatically; if several packages are found you will be asked to choose one.
Use --port/-p to set the dev server port.

Arguments after '--' are passed to the running command as-is, for example:
	 dev run -- --config=prod.yaml
	 dev run ./cmd/prod -- --verbose

Examples:
	 dev run
	 dev run ./cmd/prod
	 dev run cmd/prod/main.go
	 dev run -p 8000`,
	Args: validateTargetArgs,
	Run: func(cmd *cobra.Command, args []string) {
		target, extra := splitTargetArgs(cmd, args)
		runTarget = target
		runRun(extra)
	},
}

var runPort int

// runTarget — явно указанная цель запуска Go: .go-файл, директория или import path.
var runTarget string

// Флаги принудительного выбора языка для команд run/build/review.
// Позволяют запустить/собрать/проверить код указанного языка, игнорируя
// автоматическое определение проекта.
var forcedGo, forcedPHP, forcedJS, forcedPython bool

// forcedVersion — версия форсированного языка (флаг --version).
var forcedVersion string

func init() {
	runCmd.Flags().IntVarP(&runPort, "port", "p", 0,
		fmt.Sprintf("Port for the dev server (default: %d)", run.DefaultPort))
	installCmd.Flags().BoolVarP(&installYes, "yes", "y", false, "Non interactive mode")
	addLanguageFlags(runCmd, false)
	addLanguageFlags(buildCmd, false)
	addLanguageFlags(debugCmd, false)
	addLanguageFlags(unitCmd, false)
	buildCmd.Flags().StringVarP(&buildOutput, "output", "o", "", "Output file name for Go build (default: auto-derived from main path)")
	debugCmd.Flags().IntVarP(&debugPort, "port", "p", 0,
		fmt.Sprintf("Port for the PHP debug server (default: %d)", run.DefaultPort))
}

// addLanguageFlags регистрирует флаги --go/--php/--js/--python на команде.
// Если persistent=true — флаги добавляются как PersistentFlags (наследуются
// подкомандами, например review fix / review ai).
func addLanguageFlags(cmd *cobra.Command, persistent bool) {
	f := cmd.Flags()
	if persistent {
		f = cmd.PersistentFlags()
	}
	f.BoolVar(&forcedGo, "go", false, "Force Go runtime (ignore detection)")
	f.BoolVar(&forcedPHP, "php", false, "Force PHP runtime (ignore detection)")
	f.BoolVar(&forcedJS, "js", false, "Force JavaScript/Node.js runtime (ignore detection)")
	f.BoolVar(&forcedPython, "python", false, "Force Python runtime (ignore detection)")
	f.StringVar(&forcedVersion, "version", "", "Force language version (e.g. 8.3 for PHP)")
}

// applyForcedLanguage переопределяет язык и framework проекта на основе флагов
// --go/--php/--js/--python (если они заданы), игнорируя результат детектора.
func applyForcedLanguage(info *detector.ProjectInfo) error {
	// Выбираем язык по флагам; конфликт нескольких флагов недопустим.
	lang, flag := "", ""
	set := func(name, value string) error {
		if lang != "" {
			return fmt.Errorf(i18n.T("conflicting language flags: --%s and --%s"),
				flagName(flag), name)
		}
		lang, flag = value, name
		return nil
	}
	if forcedGo {
		if err := set("go", "go"); err != nil {
			return err
		}
	}
	if forcedPHP {
		if err := set("php", "php"); err != nil {
			return err
		}
	}
	if forcedJS {
		if err := set("js", "javascript"); err != nil {
			return err
		}
	}
	if forcedPython {
		if err := set("python", "python"); err != nil {
			return err
		}
	}

	// Версия из --version применяется к любому выбранному языку: и к
	// форсированному, и к детектированному (когда языковой флаг не задан).
	if forcedVersion != "" {
		info.LanguageVersion = forcedVersion
	}

	// Языковой флаг не задан — язык и framework оставляем детектированными.
	if lang == "" {
		return nil
	}

	// Перезаписываем информацию о проекте нужным языком.
	info.Language = lang
	// При форсировании языка версия от детектора к нему не относится —
	// сбрасываем, чтобы рантайм выбирался системный/по умолчанию,
	// если версия не задана явно через --version.
	if forcedVersion == "" {
		info.LanguageVersion = ""
	}
	switch lang {
	case "go":
		info.Framework = "go"
	case "javascript":
		info.Framework = "node"
	case "python":
		info.Framework = "python"
	case "php":
		info.Framework = "generic"
	}
	return nil
}

// flagName возвращает имя CLI-флага для внутреннего названия языка.
func flagName(lang string) string {
	if lang == "javascript" {
		return "js"
	}
	return lang
}

// detectProject определяет проект и сразу применяет принудительный язык
// из флагов --go/--php/--js/--python, если они заданы.
func detectProject(cwd string) (*detector.ProjectInfo, error) {
	info, err := detector.DetectProject(cwd)
	if err != nil {
		return nil, err
	}
	if err := applyForcedLanguage(info); err != nil {
		return nil, err
	}
	return info, nil
}

var dcrCmd = &cobra.Command{
	Use:   "dcr",
	Short: "Run docker-compose up -d and report",
	Run: func(cmd *cobra.Command, args []string) {
		runDcr()
	},
}

var prepareCmd = &cobra.Command{
	Use:   "prepare",
	Short: "Prepare project (permissions, env, vendors)",
	Run: func(cmd *cobra.Command, args []string) {
		runPrepare()
	},
}

// installYes отключает интерактивный выбор директории установки.
var installYes bool

var installCmd = &cobra.Command{
	Use:   "install [file]",
	Short: "Install dev (or specified file) to system",
	Long: `Install copies the dev executable (or a specified file) to a system directory.
If no file argument is provided, installs the currently running dev binary.
You will be prompted to choose installation directory: /usr/local/bin (default) or ~/bin.`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		var file string
		if len(args) > 0 {
			file = args[0]
		}
		runInstall(file, installYes)
	},
}

var virusCmd = &cobra.Command{
	Use:   "virus [user:pass@ip_addr]",
	Short: "Copy itself to remote server",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		runVirus(args[0])
	},
}

var buildCmd = &cobra.Command{
	Use:   "build [target]",
	Short: "Build the project",
	Long: `Build the project.

For Go projects target is an optional path to build: a .go file, a package
directory or an import path. Without target the main package is detected
automatically; if several packages are found you will be asked to choose one.

Arguments after '--' are passed to the build tool as-is, for example:
	 dev build -- -ldflags=-s
	 dev build ./cmd/prod -- -tags=prod

Examples:
	 dev build
	 dev build cmd/prod/main.go
	 dev build ./cmd/prod
	 dev build -o server ./cmd/prod`,
	Args: validateTargetArgs,
	Run: func(cmd *cobra.Command, args []string) {
		target, extra := splitTargetArgs(cmd, args)
		runBuild(target, extra)
	},
}

var unitCmd = &cobra.Command{
	Use:   "unit [args]",
	Short: "Run unit tests",
	Long: `Run unit tests for the detected language and framework.

The appropriate test runner is chosen automatically:
  - Go:        go test ./...
  - PHP:       vendor/bin/phpunit (or composer "test" script)
  - JS/Node:   npm test / yarn test / pnpm test
  - Python:    pytest / manage.py test / unittest discover
  - Ruby:      bin/rails test / bundle exec rspec / bundle exec rake test

Extra arguments are passed to the test runner, for example:
  dev unit ./internal/...
  dev unit --filter SomeTest`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runUnit(args)
	},
}

// goCmd запускает go-раннер проекта с пробросом аргументов без разбора
// cobra: DisableFlagParsing позволяет передать флаги вида "-o" как есть.
var goCmd = &cobra.Command{
	Use:   "go [args...]",
	Short: "Run the Go toolchain for the current project",
	Long: `Run the Go toolchain with the given arguments.

The current project is analyzed and the matching Go runtime is used: the
system Go from PATH when its version fits, otherwise the required version
is downloaded into dev-command. All arguments are passed to go unchanged.`,
	DisableFlagParsing: true,
	Run: func(cmd *cobra.Command, args []string) {
		runTool(cmd, "go", args)
	},
}

// phpCmd запускает php-раннер проекта с пробросом аргументов без разбора
// cobra: DisableFlagParsing позволяет передать флаги вида "-S" как есть.
var phpCmd = &cobra.Command{
	Use:   "php [args...]",
	Short: "Run the PHP runtime for the current project",
	Long: `Run the PHP runtime with the given arguments.

The current project is analyzed and the matching PHP runtime is used: the
system PHP from PATH when its version fits, otherwise the required version
is downloaded into dev-command. All arguments are passed to php unchanged.`,
	DisableFlagParsing: true,
	Run: func(cmd *cobra.Command, args []string) {
		runTool(cmd, "php", args)
	},
}

// runUnit запускает юнит-тесты проекта.
// Дополнительные аргументы пробрасываются в выбранный тестовый раннер.
func runUnit(args []string) {
	cwd, _ := os.Getwd()
	info, err := detectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Running unit tests: %s (%s)", info.Framework, info.Language)
	opts := unit.Options{
		Framework: info.Framework,
		Language:  info.Language,
		Version:   info.LanguageVersion,
		Args:      args,
	}
	if err := unit.Run(opts); err != nil {
		i18n.Red("Unit tests failed: %v", err)
	}
}

// runTool запускает раннер указанного языка с пробросом аргументов.
// При DisableFlagParsing cobra не обрабатывает -h/--help, поэтому справку
// команды показываем вручную.
func runTool(cmd *cobra.Command, language string, args []string) {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		_ = cmd.Help()
		return
	}
	if err := runner.Run(language, args); err != nil {
		i18n.Red("Error: %v", err)
		os.Exit(1)
	}
}

// buildOutput — имя выходного файла
var buildOutput string

// debugPort — порт для PHP-сервера в рамках dev debug.
var debugPort int

var debugCmd = &cobra.Command{
	Use:     "debug [params]",
	Aliases: []string{"dbg"},
	Short:   "Run the project under a debugger",
	Long: `Run the current project under a debugger.

For Go projects, Delve (dlv) is installed on demand and the program is run
under it: dlv debug <package> -- <params>. Any arguments after 'debug' are
passed to the debugged program.

For PHP projects, the local PHP must already have the Xdebug extension loaded;
the dev server is then started with Xdebug enabled, according to the project
framework (Symfony, Laravel, Yii or the built-in PHP server).

Examples:
  dev debug
  dev debug serve --addr=:8080
  dev debug --go
  dev debug --php`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runDebug(args)
	},
}

var migrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Run database migrations",
	Run: func(cmd *cobra.Command, args []string) {
		runMigrate()
	},
}

var migrateStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show migration status with lock analysis",
	Long: `Analyze the current migration process status.

Shows detailed information about:
- Migration process (PHP PID, CPU, memory, state)
- Database connection (active queries, transactions, wait events)
- Lock chains (who blocks whom)
- Doctrine migration versions (executed, pending)
- Diagnosis and recommended action

Supports PostgreSQL and MySQL databases.`,
	Run: func(cmd *cobra.Command, args []string) {
		runMigrateStatus()
	},
}

var migrateNewCmd = &cobra.Command{
	Use:   "new [name]",
	Short: "Create a new empty migration",
	Args:  cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		var name string
		if len(args) > 0 {
			name = args[0]
		}
		runMigrateNew(name)
	},
}

var dbCmd = &cobra.Command{
	Use:   "db",
	Short: "Interactive database explorer",
	Long:  "Analyze databases in the project, connect, list tables, and view data.",
	Run: func(cmd *cobra.Command, args []string) {
		if err := db.Run(); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

func runAnalyze() {
	cwd, _ := os.Getwd()
	info, err := detector.DetectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	green := color.New(color.FgGreen).SprintFunc()
	yellow := color.New(color.FgYellow).SprintFunc()
	red := color.New(color.FgRed).SprintFunc()
	cyan := color.New(color.FgCyan).SprintFunc()

	i18n.Printf("Dev version: %s\n", cyan(version.Version))
	fmt.Println()

	i18n.Cyan("=== Project Analysis ===")

	// Версия языка проекта (например "go 1.23"), если она определена.
	languageLabel := info.Language
	if info.LanguageVersion != "" {
		languageLabel = info.Language + " " + info.LanguageVersion
	}
	i18n.Printf("Language:  %s\n", green(languageLabel))
	i18n.Printf("Framework: %s\n", green(info.Framework))

	if info.HasEnv {
		i18n.Printf(".env:      %s\n", green(i18n.T("present")))
	} else {
		i18n.Printf(".env:      %s\n", red(i18n.T("missing")))
	}

	if info.HasVendor {
		i18n.Printf("Vendor:    %s\n", green(i18n.T("installed")))
	} else {
		i18n.Printf("Vendor:    %s\n", yellow(i18n.T("not installed")))
	}

	if len(info.DockerServices) > 0 {
		statuses, err := docker.GetServiceStatuses()
		if err != nil {
			// Если ошибка, выводим просто список
			i18n.Printf("Docker services: %s\n", cyan(strings.Join(info.DockerServices, ", ")))
		} else {
			var colored []string
			// Вспомогательная функция для короткого статуса
			shortStatus := func(status string) string {
				lower := strings.ToLower(status)
				switch {
				case strings.Contains(lower, "up"):
					return "up"
				case strings.Contains(lower, "exited") || strings.Contains(lower, "exit"):
					return "err"
				case strings.Contains(lower, "created"):
					return "up"
				case strings.Contains(lower, "paused"):
					return "warn"
				case strings.Contains(lower, "starting") || strings.Contains(lower, "restarting"):
					return "warn"
				default:
					return ""
				}
			}
			for _, svc := range info.DockerServices {
				status, ok := statuses[svc]
				if ok && status != "" {
					short := shortStatus(status)
					var coloredShort string
					switch short {
					case "up":
						coloredShort = green(i18n.T("up"))
					case "err":
						coloredShort = red(i18n.T("err"))
					case "warn":
						coloredShort = yellow(i18n.T("warn"))
					default:
						coloredShort = cyan(short)
					}
					colored = append(colored, svc+" ["+coloredShort+"]")
				} else {
					// Сервис без контейнера
					colored = append(colored, svc)
				}
			}
			if len(colored) == 0 {
				// Если все сервисы без контейнеров, выводим "none"
				i18n.Printf("Docker services: %s\n", yellow(i18n.T("none")))
			} else {
				i18n.Printf("Docker services: %s\n", strings.Join(colored, ", "))
			}
		}
	} else {
		i18n.Printf("Docker services: %s\n", yellow(i18n.T("none")))
	}

	if len(info.MakeCommands) > 0 {
		i18n.Printf("Make commands:   %s\n", cyan(strings.Join(info.MakeCommands, ", ")))
	} else {
		i18n.Printf("Make commands:   %s\n", yellow(i18n.T("none")))
	}

	// Databases
	if len(info.Databases) > 0 {
		var dbStrs []string
		for _, db := range info.Databases {
			loc := ""
			switch db.Location {
			case detector.LocationLocal:
				loc = i18n.T("local")
			case detector.LocationDocker:
				loc = i18n.T("docker")
			case detector.LocationRemote:
				loc = i18n.T("remote")
			default:
				loc = db.Location
			}
			dbName := db.Database
			if dbName == "" {
				dbName = db.Type // если имя БД не указано, используем тип
			}
			dbStrs = append(dbStrs, fmt.Sprintf("%s [%s] (%s:%s, %s)", dbName, loc, db.Host, db.Port, db.Type))
		}
		i18n.Printf("Databases:       %s\n", cyan(strings.Join(dbStrs, ", ")))
	} else {
		i18n.Printf("Databases:       %s\n", yellow(i18n.T("none detected")))
	}

	fmt.Println()
}

func runCache() {
	cwd, _ := os.Getwd()
	info, err := detector.DetectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Yellow("Clearing cache for %s (%s)...", info.Framework, info.Language)
	err = cache.ClearCache(info.Framework)
	if err != nil {
		i18n.Red("Failed to clear cache: %v", err)
		return
	}
	i18n.Green("Cache cleared successfully.")
}

func runLogs() {
	cwd, _ := os.Getwd()
	entries, err := logs.FindLogs(cwd)
	if err != nil {
		i18n.Red("Error finding logs: %v", err)
		return
	}

	if len(entries) == 0 {
		i18n.Yellow("No log files or docker containers found.")
		return
	}

	i18n.Cyan("Available logs:")
	for i, entry := range entries {
		typ := entry.Type
		if typ == "docker" {
			i18n.Yellow("  %d) [docker] %s", i+1, entry.Path)
		} else {
			i18n.White("  %d) [file]   %s", i+1, entry.Path)
		}
	}

	input := prompt.Line(os.Stdin, os.Stdout, i18n.T("\nSelect log number to open: "))
	if input == "" {
		return
	}
	idx, err := strconv.Atoi(input)
	if err != nil || idx < 1 || idx > len(entries) {
		i18n.Red("Invalid selection")
		return
	}

	selected := entries[idx-1]
	i18n.Green("Opening %s (%s)...", selected.Path, selected.Type)
	err = logs.OpenLogInLnav(selected.Path, selected.Type)
	if err != nil {
		i18n.Red("Failed to open log: %v", err)
	}
}

func runRun(extraArgs []string) {
	cwd, _ := os.Getwd()
	info, err := detectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Running project: %s (%s)", info.Framework, info.Language)
	opts := run.RunOptions{
		Port:      runPort,
		PublicDir: info.PublicDir,
		Version:   info.LanguageVersion,
		Target:    runTarget,
		ExtraArgs: extraArgs,
	}
	err = run.RunProjectWithOptions(info.Framework, info.Language, opts)
	if err != nil {
		i18n.Red("Failed to run project: %v", err)
	}
}

func runDcr() {
	i18n.Cyan("Starting docker-compose...")
	err := docker.ComposeUp()
	if err != nil {
		i18n.Red("Docker compose failed: %v", err)
	}
}

func runPrepare() {
	cwd, _ := os.Getwd()
	info, err := detector.DetectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Yellow("Preparing project...")
	err = prepare.PrepareProject(info.Framework, info.Language)
	if err != nil {
		i18n.Red("Preparation failed: %v", err)
		return
	}
	i18n.Green("Project prepared successfully.")
}

func runInstall(file string, nonInteractive bool) {
	i18n.Cyan("Installing dev...")
	if err := install.Install(file, install.Options{NonInteractive: nonInteractive}); err != nil {
		i18n.Red("Install failed: %v", err)
	}
}

func runVirus(path string) {
	i18n.Cyan("Copying to remote server %s...", path)
	err := virus.Virus(path)
	if err != nil {
		i18n.Red("Virus command failed: %v", err)
		return
	}
	i18n.Green("Copy successful.")
}

func runBuild(target string, extraArgs []string) {
	cwd, _ := os.Getwd()
	info, err := detectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Building project: %s (%s)", info.Framework, info.Language)
	err = build.BuildProject(info.Framework, info.Language, info.LanguageVersion, buildOutput, target, extraArgs)
	if err != nil {
		i18n.Red("Build failed: %v", err)
		return
	}
	i18n.Green("Build successful.")
}

// splitTargetArgs делит позиционные аргументы команд run/build на
// необязательную цель (до разделителя --) и аргументы, пробрасываемые
// в запускаемую или собираемую команду (после --).
func splitTargetArgs(cmd *cobra.Command, args []string) (target string, extra []string) {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		dash = len(args)
	}
	if dash > 0 {
		target = args[0]
	}
	if dash < len(args) {
		extra = args[dash:]
	}
	return target, extra
}

// validateTargetArgs допускает не более одной цели до разделителя --.
// Аргументы после -- не ограничиваются: они пробрасываются в команду.
func validateTargetArgs(cmd *cobra.Command, args []string) error {
	before := len(args)
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		before = dash
	}
	if before > 1 {
		return fmt.Errorf("accepts at most 1 target before \"--\", received %d", before)
	}
	return nil
}

func runDebug(params []string) {
	cwd, _ := os.Getwd()
	info, err := detectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Debugging project: %s (%s)", info.Framework, info.Language)
	opts := debug.Options{
		Framework: info.Framework,
		Language:  info.Language,
		Version:   info.LanguageVersion,
		PublicDir: info.PublicDir,
		Params:    params,
		Port:      debugPort,
	}
	if err := debug.Run(opts); err != nil {
		i18n.Red("Debug failed: %v", err)
	}
}

func runMigrate() {
	cwd, _ := os.Getwd()
	info, err := detector.DetectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Running migrations for %s (%s)", info.Framework, info.Language)
	err = migrate.RunMigrations(info.Framework, info.Language)
	if err != nil {
		i18n.Red("Migration failed: %v", err)
		return
	}
	i18n.Green("Migrations completed successfully.")
}

func runMigrateStatus() {
	err := migrate.RunMigrationStatus()
	if err != nil {
		i18n.Red("Migration status error: %v", err)
	}
}

func runMigrateNew(name string) {
	cwd, _ := os.Getwd()
	info, err := detector.DetectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		return
	}

	i18n.Green("Creating new migration for %s (%s)", info.Framework, info.Language)
	err = migrate.CreateNewMigration(info.Framework, info.Language, name)
	if err != nil {
		i18n.Red("Failed to create migration: %v", err)
		return
	}
	i18n.Green("Migration created successfully.")
}

var portCmd = &cobra.Command{
	Use:   "port [address]",
	Short: "Check if port is occupied and show process info",
	Long: `Check if a port is occupied and show detailed information about the process using it.
Uses lsof, ss, and nmap for detection.

Examples:
  dev port 127.0.0.1:1000
  dev port :8080
  dev port localhost:3306`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		runPortCheck(args[0])
	},
}

var curlCmd = &cobra.Command{
	Use:   "curl <url> [method]",
	Short: "Make HTTP request and show/save response",
	Long: `Make an HTTP request to the specified URL and interactively choose
to display the response or save it to a file.

Automatically prepends https:// if no protocol is specified.
Uses --insecure mode (skips TLS certificate verification).

Methods: GET (default), POST, PUT, DELETE

Examples:
  dev curl example.com
  dev curl example.com POST
  dev curl https://api.example.com PUT
  dev curl http://localhost:8080/api DELETE`,
	Args: cobra.RangeArgs(1, 2),
	Run: func(cmd *cobra.Command, args []string) {
		url := args[0]
		method := "GET"
		if len(args) > 1 {
			method = args[1]
		}
		runCurl(url, method)
	},
}

func runPortCheck(addr string) {
	err := port.CheckPort(addr)
	if err != nil {
		i18n.Red("Error: %v", err)
	}
}

func runCurl(url, method string) {
	err := curl.Run(url, method)
	if err != nil {
		i18n.Red("Error: %v", err)
	}
}

var selfUpdateCmd = &cobra.Command{
	Use:   "self-update",
	Short: "Update dev to the latest version",
	Long: `Download the latest dev binary from GitHub releases and install it.
The binary is downloaded to the home directory, installed via 'dev install',
and then the temporary file is removed.`,
	Run: func(cmd *cobra.Command, args []string) {
		if err := update.SelfUpdate("dev"); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

var selfConfigCmd = &cobra.Command{
	Use:   "self-config",
	Short: "Open AI configuration file for editing",
	Long: `Open the AI configuration file (~/dev-command/main.conf) for editing.
Creates the file with default empty parameters if it doesn't exist.
Uses $EDITOR or nano by default.`,
	Run: func(cmd *cobra.Command, args []string) {
		if err := ai.EditConfig(); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

var selfCommandCmd = &cobra.Command{
	Use:   "self-command",
	Short: "Open custom commands config for editing",
	Long: `Open the custom commands config (~/dev-command/custom.yml) for editing.
Creates the file with a default template if it doesn't exist.
Uses $EDITOR or nano by default.

Unknown 'dev <name>' invocations are matched against custom commands defined in
the global config above or in a project-local .custom file in the directory
where dev is invoked. Local commands override global ones with the same name.

Custom Command format (YAML):

	 commands:
	   <name>:
	     description: <text>
	     subcommands:
	       - <shell command>
	     params:
	       - name: <ENV_NAME>
	         description: <text>
	         default: <value>
	     path: <directory>

Variables available in subcommands:
	 $(current_dir), $(language), $(framework).`,
	Run: func(cmd *cobra.Command, args []string) {
		if err := custom.Edit(); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

// recipeForce — принудительно обновить индекс и файл рецепта из репозитория.
var recipeForce bool

var recipeCmd = &cobra.Command{
	Use:   "recipe [name] [args...]",
	Short: "List and run recipes from the recipe repository",
	Long: `List recipes stored in the recipe repository or run one by name.

Without arguments the command downloads repository.yml from the repository
root and prints all recipe names with descriptions.

With a recipe name the command downloads the recipe into the local cache,
prints its name, description and cache time, and asks whether to run it.
Use --force to refresh a cached recipe from the repository.

Parameters taken from the environment, or asked
interactively and exported to subcommands. For example:
	 dev recipe frpc 8000
	 dev recipe deploy DEPLOY_ENV=production`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		if err := recipe.Run(args, recipeForce); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

var aiCmd = &cobra.Command{
	Use:   "ai <text>",
	Short: "Ask AI to generate and execute commands",
	Long: `Send a request to an AI model (OpenAI-compatible API) to generate
a list of terminal commands based on your description.

The AI analyzes the current project context and suggests commands.
You can then choose to execute them one by one or refine the request.

Configuration is stored in ~/dev-command/main.conf (user config)
or /etc/dev-command/main.conf (system fallback).
Use 'dev self-config' to set up your API endpoint, token, and model.`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		text := strings.Join(args, " ")
		cwd, _ := os.Getwd()
		info, err := detectProject(cwd)
		if err != nil {
			i18n.Red("Error detecting project: %v", err)
			return
		}
		if err := ai.RunAI(info, text); err != nil {
			i18n.Red("Error: %v", err)
		}
	},
}

// Флаги dev flow / dev flow copy / dev flow move для неинтерактивного запуска.
// Команды выполняются по одной, а значения по умолчанию совпадают, поэтому
// переменные общие и не смешивают состояние между запусками.
var (
	flowBranch    string
	flowFrom      string
	flowDays      int
	flowChanges   string
	flowDeleteOld bool
)

var flowCmd = &cobra.Command{
	Use:   "flow [branch]",
	Short: "Switch branch or create a new one, preserving your work",
	Long: `Move between branches without losing work.

Without flags the command shows recent non-root branches (your own first) and
asks for a branch name or number. Uncommitted changes are stashed under the
target branch name and restored on the target branch. A stash is dropped only
after it was applied successfully.

With --branch the command runs non-interactively.

Examples:
  dev flow
  dev flow feature/login
  dev flow --branch feature/login
  dev flow --branch feature/login --from develop`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		branch := flowBranch
		if len(args) > 0 {
			if branch != "" {
				i18n.Red("Error: branch is set both as an argument and with --branch")
				os.Exit(1)
			}
			branch = args[0]
		}
		opts := flow.Options{Branch: branch, From: flowFrom, Days: flowDays}
		if err := flow.Run(opts); err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
	},
}

var flowMoveCmd = &cobra.Command{
	Use:   "move",
	Short: "Move your work into a new branch and optionally delete the old one",
	Long: `Create a new branch from a base branch, move either uncommitted changes or
all unique changes of the current branch into it, then optionally delete the
previous branch.

Without flags the command asks for the new branch name, the base branch, what
to move and whether to delete the previous branch. With --branch it runs
non-interactively; use --delete-old to remove the previous branch automatically.

The previous branch is kept when it is a root branch or when it has commits
that were not moved.

Examples:
  dev flow move
  dev flow move --branch hotfix/login
  dev flow move --branch hotfix/login --from main --changes all --delete-old`,
	Run: func(cmd *cobra.Command, args []string) {
		changes, err := flow.ParseCopyChanges(flowChanges)
		if err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
		opts := flow.MoveOptions{
			CopyOptions: flow.CopyOptions{
				Options: flow.Options{
					Branch: flowBranch,
					From:   flowFrom,
					Days:   flowDays,
				},
				Changes: changes,
			},
			DeleteOld: flowDeleteOld,
		}
		if err := flow.RunMove(opts); err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
	},
}

var flowCopyCmd = &cobra.Command{
	Use:   "copy",
	Short: "Create a branch and copy your work into it",
	Long: `Create a new branch from a base branch and copy either uncommitted
changes or all unique changes of the current branch.

Without flags the command asks for the new branch name, the base branch and
what to copy. With --branch it runs non-interactively.

Examples:
  dev flow copy
  dev flow copy --branch hotfix/login
  dev flow copy --branch hotfix/login --from main --changes all`,
	Run: func(cmd *cobra.Command, args []string) {
		changes, err := flow.ParseCopyChanges(flowChanges)
		if err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
		opts := flow.CopyOptions{
			Options: flow.Options{
				Branch: flowBranch,
				From:   flowFrom,
				Days:   flowDays,
			},
			Changes: changes,
		}
		if err := flow.RunCopy(opts); err != nil {
			i18n.Red("Error: %v", err)
			os.Exit(1)
		}
	},
}

func init() {
	flowCmd.Flags().StringVarP(&flowBranch, "branch", "b", "",
		"Target branch name (non-interactive)")
	flowCmd.Flags().StringVar(&flowFrom, "from", "",
		"Base branch for a new branch")
	flowCmd.Flags().IntVar(&flowDays, "days", flow.DefaultDays,
		"Show branches active during the last N days")
	flowCopyCmd.Flags().StringVarP(&flowBranch, "branch", "b", "",
		"New branch name (non-interactive)")
	flowCopyCmd.Flags().StringVar(&flowFrom, "from", "",
		"Base branch to fork from")
	flowCopyCmd.Flags().StringVar(&flowChanges, "changes", "uncommitted",
		"What to copy: uncommitted|all")
	flowCopyCmd.Flags().IntVar(&flowDays, "days", flow.DefaultDays,
		"Show branches active during the last N days")
	flowMoveCmd.Flags().StringVarP(&flowBranch, "branch", "b", "",
		"New branch name (non-interactive)")
	flowMoveCmd.Flags().StringVar(&flowFrom, "from", "",
		"Base branch to fork from")
	flowMoveCmd.Flags().StringVar(&flowChanges, "changes", "uncommitted",
		"What to move: uncommitted|all")
	flowMoveCmd.Flags().IntVar(&flowDays, "days", flow.DefaultDays,
		"Show branches active during the last N days")
	flowMoveCmd.Flags().BoolVar(&flowDeleteOld, "delete-old", false,
		"Delete the previous branch after moving")
}

var checkAll bool
var checkCommit int
var checkBranch string
var checkCode bool
var checkExpand bool
var checkBudget int

var checkCmd = &cobra.Command{
	Use:     "review",
	Aliases: []string{"check"},
	Short:   "Run static code analysis with linters",
	Long: `Run static code analysis on the current project using linters
appropriate for the detected language and framework.

By default the analysis runs in dry-run mode (issues are only reported).
Use 'dev review fix' to automatically fix fixable issues.

Available non-interactive flags to choose the scope:
	 dev review --all
	 dev review --commit=3
	 dev review --branch=master
	 dev review --code

Arguments after '--' are passed to the linters as-is, for example:
	 dev review --code -- --max-diagnostics=none`,
	Run: func(cmd *cobra.Command, args []string) {
		runCheck(check.Options{LintArgs: args})
	},
}

var checkFixCmd = &cobra.Command{
	Use:   "fix",
	Short: "Run static analysis and fix issues",
	Long: `Run static code analysis and automatically fix issues
where the tooling supports it.

Arguments after '--' are passed to the linters as-is.`,
	Run: func(cmd *cobra.Command, args []string) {
		runCheck(check.Options{Mode: check.ModeFix, LintArgs: args})
	},
}

var checkAICmd = &cobra.Command{
	Use:   "ai [text]",
	Short: "AI-powered code review",
	Long: `Send the changed code to a neural network for an AI code review.

The command collects the changed files (git diff), asks what to send,
and requests the AI to find real, critical problems without inventing
issues that do not exist. The AI response is then printed.

You can pass an optional instruction, for example:
	 dev review ai Проверь на уязвимости нулевого дня

Use the same scope flags as 'dev review':
	 dev review ai --all
	 dev review ai --commit=3
	 dev review ai --branch=master

Use --expand to add whole functions around the changed lines
until the context budget is reached:
	 dev review ai --expand`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runCheckAI(strings.Join(args, " "))
	},
}

func init() {
	rootCmd.PersistentFlags().String("lang", "", "Interface language (en|ru; default: INTERFACE_LANG or environment)")
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		value, _ := cmd.Flags().GetString("lang")
		if value == "" {
			return nil
		}
		lang, err := i18n.Parse(value)
		if err != nil {
			return err
		}
		i18n.SetLang(lang)
		return nil
	}
	recipeCmd.Flags().BoolVarP(&recipeForce, "force", "f", false, "Force refresh the recipe index and recipe from the repository")
	// PersistentFlags — подкоманды fix/ai наследуют эти флаги.
	checkCmd.PersistentFlags().BoolVar(&checkAll, "all", false, "Check all code")
	checkCmd.PersistentFlags().IntVar(&checkCommit, "commit", 0, "Check changed code plus last N commits")
	checkCmd.PersistentFlags().StringVar(&checkBranch, "branch", "", "Check diff with the given branch (master|develop)")
	checkCmd.PersistentFlags().BoolVar(&checkCode, "code", false, "Check only changed code")
	checkAICmd.Flags().BoolVar(&checkExpand, "expand", false, "Expand changed regions to whole functions within the context budget")
	checkAICmd.Flags().IntVar(&checkBudget, "budget", 0, "Context budget in characters for AI review")
	addLanguageFlags(checkCmd, true)
}

// runCheck запускает статическую проверку кода.
// Неинтерактивные флаги имеют приоритет; при их отсутствии — интерактивный выбор.
func runCheck(opts check.Options) {
	cwd, _ := os.Getwd()
	if err := applyCheckScopeFlags(&opts); err != nil {
		i18n.Red("Error: %v", err)
		os.Exit(1)
	}

	info, err := detectProject(cwd)
	if err != nil {
		i18n.Red("Error detecting project: %v", err)
		os.Exit(1)
	}

	if err := check.Run(info, opts); err != nil {
		os.Exit(1)
	}
}

// runCheckAI запускает AI-код-ревью изменённого кода.
// Использует те же флаги выбора объёма, что и обычный dev check.
// text — необязательная инструкция пользователя к ревью.
// Любой непройденный исход завершает процесс с кодом 1, чтобы CI падал.
func runCheckAI(text string) {
	cwd, _ := os.Getwd()

	opts := check.Options{Expand: checkExpand, Budget: checkBudget}
	if err := applyCheckScopeFlags(&opts); err != nil {
		i18n.RedErr("Error: %v", err)
		os.Exit(1)
	}

	info, err := detectProject(cwd)
	if err != nil {
		i18n.RedErr("Error detecting project: %v", err)
		os.Exit(1)
	}

	if err := check.RunAI(info, opts, text); err != nil {
		if !errors.Is(err, check.ErrCriticalFindings) {
			i18n.RedErr("AI check failed: %v", err)
		}
		os.Exit(1)
	}
}

// applyCheckScopeFlags заполняет Options в зависимости от флагов:
// --all, --commit=N, --branch=NAME. Если ни один не задан — интерактивный выбор.
func applyCheckScopeFlags(opts *check.Options) error {
	switch {
	case checkAll:
		s := check.ScopeAll()
		opts.Scope = &s
	case checkCommit > 0:
		s, err := check.ScopeCommits(checkCommit)
		if err != nil {
			return err
		}
		opts.Scope = &s
	case checkBranch != "":
		s, err := check.ScopeDiff(checkBranch)
		if err != nil {
			return fmt.Errorf("invalid --branch: %w", err)
		}
		opts.Scope = &s
	case checkCode:
		s, err := check.ScopeChanged()
		if err != nil {
			return err
		}
		opts.Scope = &s
	default:
		opts.Interactive = true
	}
	return nil
}

// runRoot обрабатывает вызовы корневой команды.
// Без аргументов выполняется анализ проекта. Незнакомая команда сверяется
// с пользовательскими командами из ~/dev-command/custom.yml и локального
// файла .custom директории запуска и, если найдена, запускается с пробросом
// параметров: текущий путь, язык, фреймворк, аргументы и ввод.
func runRoot(args []string) {
	if len(args) == 0 {
		runAnalyze()
		return
	}

	name := args[0]
	cwd, _ := os.Getwd()

	// Определяем проект, чтобы пробросить язык и фреймворк в команду.
	// Ошибка детекции не блокирует запуск пользовательской команды.
	lang, framework := "", ""
	if info, err := detectProject(cwd); err == nil {
		lang = info.Language
		framework = info.Framework
	}

	cfg, err := custom.LoadAll(cwd)
	if err != nil {
		i18n.Red("Failed to load custom commands: %v", err)
		os.Exit(1)
		return
	}

	ctx := custom.Context{
		Dir:       cwd,
		Language:  lang,
		Framework: framework,
		Args:      args[1:],
		Input:     os.Stdin,
	}
	found, err := cfg.RunCommand(name, ctx)
	if err != nil {
		i18n.Red("Custom command %q failed: %v", name, err)
		os.Exit(1)
		return
	}
	if !found {
		i18n.Red("Unknown command %q for \"dev\"", name)
		if names := cfg.NamesFor(ctx); len(names) > 0 {
			i18n.Yellow("Available custom commands: %s", strings.Join(names, ", "))
		}
		fmt.Fprintln(os.Stderr, i18n.T("Run 'dev --help' for usage."))
		os.Exit(1)
	}
}

// localizeCommand переводит пользовательские текстовые поля команды cobra.
// Поле Use не переводится — это синтаксис вызова команды.
func localizeCommand(cmd *cobra.Command) {
	if cmd.Short != "" {
		cmd.Short = i18n.T(cmd.Short)
	}
	if cmd.Long != "" {
		cmd.Long = i18n.T(cmd.Long)
	}
	if cmd.Example != "" {
		cmd.Example = i18n.T(cmd.Example)
	}
}

// localizeCommandTree локализует команду и все её подкоманды рекурсивно.
func localizeCommandTree(cmd *cobra.Command) {
	localizeCommand(cmd)
	for _, c := range cmd.Commands() {
		localizeCommandTree(c)
	}
}

func main() {
	rootCmd.AddCommand(analyzeCmd)
	rootCmd.AddCommand(cacheCmd)
	rootCmd.AddCommand(logsCmd)
	rootCmd.AddCommand(runCmd)
	rootCmd.AddCommand(dcrCmd)
	rootCmd.AddCommand(prepareCmd)
	rootCmd.AddCommand(installCmd)
	rootCmd.AddCommand(virusCmd)
	rootCmd.AddCommand(buildCmd)
	rootCmd.AddCommand(unitCmd)
	rootCmd.AddCommand(goCmd)
	rootCmd.AddCommand(phpCmd)
	rootCmd.AddCommand(debugCmd)
	rootCmd.AddCommand(migrateCmd)
	rootCmd.AddCommand(dbCmd)
	rootCmd.AddCommand(portCmd)
	rootCmd.AddCommand(curlCmd)
	rootCmd.AddCommand(selfUpdateCmd)
	rootCmd.AddCommand(selfConfigCmd)
	rootCmd.AddCommand(selfCommandCmd)
	rootCmd.AddCommand(recipeCmd)
	rootCmd.AddCommand(aiCmd)
	rootCmd.AddCommand(ragCmd)
	rootCmd.AddCommand(searchCmd)
	rootCmd.AddCommand(checkCmd)
	checkCmd.AddCommand(checkFixCmd)
	checkCmd.AddCommand(checkAICmd)
	rootCmd.AddCommand(flowCmd)
	flowCmd.AddCommand(flowCopyCmd)
	flowCmd.AddCommand(flowMoveCmd)
	migrateCmd.AddCommand(migrateStatusCmd)
	migrateCmd.AddCommand(migrateNewCmd)
	// Разрешаем произвольные аргументы на корне, чтобы перехватывать
	// незнакомые команды и сверять их с пользовательскими командами.
	rootCmd.Args = cobra.ArbitraryArgs
	// Default action is analyze; незнакомые команды обрабатываются в runRoot.
	rootCmd.Run = func(cmd *cobra.Command, args []string) {
		runRoot(args)
	}

	i18n.SetLang(ai.LanguageFromConfig())

	// Локализуем текст справки для всего дерева команд.
	localizeCommandTree(rootCmd)

	// Ошибку печатает main, а не cobra: иначе сообщение дублируется.
	rootCmd.SilenceErrors = true

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, i18n.T("Error: %v", err))
		os.Exit(1)
	}
}
