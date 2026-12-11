package check

import (
	"errors"

	"dev/internal/detector"
	"dev/internal/i18n"
	"dev/internal/toolchain"
)

// Options — параметры запуска команды dev check.
type Options struct {
	Mode Mode // ModeDryRun (по умолчанию) или ModeFix
	// Scope — явно заданный объём проверки. Если nil, объём определяется
	// автоматически: интерактивным выбором либо дефолтным.
	Scope *Scope
	// Interactive — запросить объём у пользователя, если Scope не задан.
	Interactive bool
	// Expand — дополнять текст ревью целыми функциями вокруг изменённых
	// строк в пределах общего бюджета символов.
	Expand bool
	// Budget — бюджет символов текста кода для AI-ревью.
	// Если не указан, используется ai.MaxReviewTotalChars.
	Budget int
	// LintArgs — дополнительные аргументы, передаваемые линтерам как есть.
	// Позволяют задать специфичные для конкретного линтера флаги, которые
	// dev не выставляет сам (например, biome --max-diagnostics).
	LintArgs []string
}

// Run выполняет статическую проверку кода анализаторами.
// Выбор проверок строится по расширениям файлов выбранного объёма,
// а не по типу проекта: для каждого языка, представленного в scope,
// запускаются его линтеры и языко-специфичные проверки (php -l, npm run).
// Ошибки отдельных линтеров выводятся в консоль и не прерывают остальные
// проверки. Возвращается объединённая ошибка, если хотя бы одна проверка
// завершилась неуспешно
func Run(info *detector.ProjectInfo, opts Options) error {
	// Определяем объём проверки.
	scope := resolveScope(opts)

	if len(scope.Files) > 0 {
		i18n.Yellow("Scope: %s (%d files)", scope.Name, len(scope.Files))
	} else {
		i18n.Yellow("Scope: %s (all files)", scope.Name)
	}

	modeLabel := "dry-run"
	if opts.Mode == ModeFix {
		modeLabel = "fix"
	}
	i18n.Cyan("Mode: %s\n", modeLabel)

	// Языки определяем по расширениям файлов выбранного объёма.
	langs := languagesInFiles(scope.Files)

	// Fallback для полной проверки вне git-репозитория: файлов из git нет,
	// но язык проекта известен — проверяем весь код этого языка.
	if len(langs) == 0 && scope.kind == scopeAll && info.Language != "" && info.Language != "unknown" {
		langs = []string{info.Language}
	}

	if len(langs) == 0 {
		i18n.Yellow("No files with supported extensions found in scope. Nothing to check.")
		return nil
	}

	var errs []error
	for _, lang := range langs {
		// Версия из детектора применяется только к языку проекта, чтобы
		// в мультиязычном проекте не подставлять версию чужого языка.
		version := ""
		if info.Language == lang {
			version = info.LanguageVersion
		}
		if err := runLanguage(lang, version, scope, opts.Mode, opts.LintArgs); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// runLanguage запускает все проверки одного языка: гарантирует наличие
// линтеров (и их вендоров), прогоняет их по файлам scope и выполняет
// языко-специфичные проверки (php -l, npm run typecheck).
func runLanguage(language, version string, scope Scope, mode Mode, lintArgs []string) error {
	i18n.Green("Language: %s", language)

	manager, programs, err := ensurePrograms(language, version)
	if err != nil {
		i18n.Red("Could not prepare %s linters: %v", language, err)
		return err
	}

	var errs []error
	for _, prog := range programs {
		if _, isRuntime := prog.(toolchain.Runtime); isRuntime {
			continue
		}
		// golangci-lint запускается из корня Go-модуля (который может лежать
		// в подпапке проекта), поэтому обрабатывается отдельно.
		if prog.Name() == "golangci-lint" {
			if err := runGoLint(manager, prog, scope, mode, lintArgs); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		args, ok := buildArgs(prog, scope, mode, lintArgs)
		if !ok {
			i18n.Yellow("No files for %s in scope. Skipping.", prog.Name())
			continue
		}
		printProgramHeader(prog)
		if err := runProgram(manager, prog, args, "."); err != nil {
			i18n.Red("%s finished with error: %v", prog.Name(), err)
			errs = append(errs, err)
		}
	}

	if language == "php" {
		if err := runPhpLint(manager, programs, scope); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// resolveScope определяет объём проверки на основе опций.
func resolveScope(opts Options) Scope {
	if opts.Scope != nil {
		return *opts.Scope
	}
	if opts.Interactive {
		return promptScope()
	}
	return ScopeDefault()
}
