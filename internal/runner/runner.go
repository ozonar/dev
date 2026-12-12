// Package runner запускает инструменты языка проекта (go, php) напрямую.
package runner

import (
	"os"
	"os/exec"

	"dev/internal/detector"
	"dev/internal/toolchain"
)

// Run выполняет раннер указанного языка с аргументами args.
//
// Версия раннера берётся из проекта, если его язык совпадает с language;
// иначе используется последняя доступная версия (системная либо скачанная).
// Аргументы передаются в раннер как есть.
func Run(language string, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// Проект с другим языком или без распознанных маркеров — не ошибка:
	// тогда рантайм выбирается по последней доступной версии.
	version := ""
	if info, err := detector.DetectProject(cwd); err == nil {
		version = versionFor(info, language)
	}

	runtimePath, err := toolchain.ResolveRuntime(language, version)
	if err != nil {
		return err
	}

	cmd := exec.Command(runtimePath, args...)
	cmd.Env = envFor(language)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// envFor возвращает окружение для запуска раннера. Для Go выставляется
// GOTOOLCHAIN=local, чтобы использовался ровно выбранный рантайм без
// авто-докачки другого тулчейна; для остальных языков переменная неприменима.
func envFor(language string) []string {
	if language == "go" {
		return append(os.Environ(), "GOTOOLCHAIN=local")
	}
	return os.Environ()
}

// versionFor возвращает версию языка из проекта, если язык проекта совпадает
// с запрошенным инструментом. Для остальных случаев возвращается пустая
// строка, что означает «последняя доступная версия» для toolchain.ResolveRuntime.
func versionFor(info *detector.ProjectInfo, language string) string {
	if info != nil && info.Language == language {
		return info.LanguageVersion
	}
	return ""
}
