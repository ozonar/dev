package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dev/internal/toolchain"
)

// TestBuildArgs_GolangciGuard проверяет, что buildArgs не обрабатывает
// golangci-lint: в runLanguage программа маршрутизируется в runGoLint
// (которому нужен корень Go-модуля), поэтому прямой вызов buildArgs для неё
// считается ошибкой маршрутизации и возвращает ok=false. Сама логика запуска
// golangci-lint покрыта тестами goLintRuns/buildGoLintArgs в gomod_test.go.
func TestBuildArgs_GolangciGuard(t *testing.T) {
	prog := goLinter(toolchain.NewGo(""))
	if _, ok := buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeDryRun, nil); ok {
		t.Error("buildArgs must not accept golangci-lint; it is routed to runGoLint")
	}
}

// TestBuildArgs_Phpstan проверяет построение аргументов PHPStan.
func TestBuildArgs_Phpstan(t *testing.T) {
	prog := phpStanLinter(toolchain.NewPhp(""))

	args, ok := buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeDryRun, nil)
	if !ok {
		t.Fatal("phpstan must run for the all-code scope")
	}
	if got := strings.Join(args, " "); got != "analyse --memory-limit=1G --level=5 ." {
		t.Errorf("phpstan dry-run all args = %q, want %q", got, "analyse --memory-limit=1G --level=5 .")
	}

	scope := Scope{Name: "changed", Files: []string{"src/a.php"}}
	args, ok = buildArgs(prog, scope, ModeFix, nil)
	if !ok {
		t.Fatal("phpstan must run when PHP files exist")
	}
	if got := strings.Join(args, " "); got != "analyse --memory-limit=1G --level=5 src/a.php" {
		t.Errorf("phpstan fix args = %q, want %q", got, "analyse --memory-limit=1G --level=5 src/a.php")
	}

	// Нет PHP-файлов в scope — программу не запускаем (пункт 5).
	noPHP := Scope{Name: "changed", Files: []string{"readme.md"}}
	if _, ok := buildArgs(prog, noPHP, ModeDryRun, nil); ok {
		t.Error("phpstan must not run without PHP files in the changed scope")
	}
}

// TestBuildArgs_PhpCsFixer проверяет построение аргументов PHP CS Fixer.
func TestBuildArgs_PhpCsFixer(t *testing.T) {
	prog := phpCsFixerLinter(toolchain.NewPhp(""))
	// Конфиг генерируется в папке девконфига и всегда передаётся через --config.
	cfg := ensurePhpCsFixerConfig(".")
	configArg := "--config=" + cfg

	// Dry-run добавляет флаг --dry-run и конфиг. Кэш всегда отключён.
	args, ok := buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeDryRun, nil)
	if !ok {
		t.Fatal("php-cs-fixer must run for the all-code scope")
	}
	want := "fix --using-cache=no --dry-run " + configArg + " ."
	if got := strings.Join(args, " "); got != want {
		t.Errorf("php-cs-fixer dry-run all args = %q, want %q", got, want)
	}

	// Fix-режим убирает --dry-run, но сохраняет конфиг и пути файлов.
	scope := Scope{Name: "changed", Files: []string{"src/a.php"}}
	args, ok = buildArgs(prog, scope, ModeFix, nil)
	if !ok {
		t.Fatal("php-cs-fixer must run when PHP files exist")
	}
	want = "fix --using-cache=no " + configArg + " src/a.php"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("php-cs-fixer fix args = %q, want %q", got, want)
	}
}

// TestProgramsFor проверяет набор линтеров для языков.
// Фабрика PhpProgram не обращается к сети, поэтому тест безопасен.
func TestProgramsFor(t *testing.T) {
	progs, err := programsFor("go", "")
	if err != nil || len(progs) != 1 || progs[0].Name() != "golangci-lint" {
		t.Errorf("programsFor(go) = %v, err = %v", progs, err)
	}

	// Для PHP возвращаются только линтеры; php лежит в их Require (вендорах).
	progs, err = programsFor("php", "8.3")
	if err != nil {
		t.Fatalf("programsFor(php) error = %v", err)
	}
	if len(progs) != 2 {
		t.Errorf("programsFor(php) length = %d, want 2", len(progs))
	} else if progs[0].Name() != "phpstan" || progs[1].Name() != "php-cs-fixer" {
		t.Errorf("programsFor(php) names = %v", progs)
	}

	// JavaScript/TypeScript (Node) — один анализатор Biome.
	progs, err = programsFor("javascript", "")
	if err != nil {
		t.Fatalf("programsFor(javascript) error = %v", err)
	}
	if len(progs) != 1 || progs[0].Name() != "biome" {
		t.Errorf("programsFor(javascript) = %v, want [biome]", progs)
	}

	// Python — один анализатор Ruff.
	progs, err = programsFor("python", "")
	if err != nil {
		t.Fatalf("programsFor(python) error = %v", err)
	}
	if len(progs) != 1 || progs[0].Name() != "ruff" {
		t.Errorf("programsFor(python) = %v, want [ruff]", progs)
	}

	progs, err = programsFor("ruby", "")
	if err != nil || progs != nil {
		t.Errorf("programsFor(ruby) = %v, err = %v", progs, err)
	}
}

// TestGoLinterVersion фиксирует версию golangci-lint: она должна быть собрана
// с Go не ниже целевой версии проектов, иначе линтер завершается ошибкой
// несовместимости версий. Версия 2.15.0 собрана с go1.27.
func TestGoLinterVersion(t *testing.T) {
	prog := goLinter(toolchain.NewGo(""))
	if prog.Version() != "2.15.0" {
		t.Errorf("golangci-lint version = %q, want 2.15.0", prog.Version())
	}
	if !strings.Contains(prog.URL(), "/v2.15.0/") {
		t.Errorf("golangci-lint URL = %q, want release v2.15.0", prog.URL())
	}
}

// TestBiomeLinter проверяет описание Biome: одиночный файл (без архива),
// исполняемый файл и корректный URL.
func TestBiomeLinter(t *testing.T) {
	prog := biomeLinter()
	if prog.Name() != "biome" {
		t.Errorf("biome name = %q", prog.Name())
	}
	if prog.Archive() != "" {
		t.Errorf("biome archive = %q, want empty (single file)", prog.Archive())
	}
	if prog.Binary() == "" || prog.URL() == "" {
		t.Errorf("biome binary/url empty: %+v", prog)
	}
	if prog.FullCommand() != "{biome}" {
		t.Errorf("biome fullCommand = %q", prog.FullCommand())
	}
	if len(prog.Require()) != 0 {
		t.Errorf("biome require = %v, want none", prog.Require())
	}
}

// TestRuffLinter проверяет описание Ruff: tar.gz архив и корректный URL.
func TestRuffLinter(t *testing.T) {
	prog := ruffLinter()
	if prog.Name() != "ruff" {
		t.Errorf("ruff name = %q", prog.Name())
	}
	if prog.Archive() != "tar.gz" {
		t.Errorf("ruff archive = %q, want tar.gz", prog.Archive())
	}
	if prog.Binary() == "" || prog.URL() == "" {
		t.Errorf("ruff binary/url empty: %+v", prog)
	}
	if prog.FullCommand() != "{ruff}" {
		t.Errorf("ruff fullCommand = %q", prog.FullCommand())
	}
	if len(prog.Require()) != 0 {
		t.Errorf("ruff require = %v, want none", prog.Require())
	}
}

// TestBuildArgs_Biome проверяет построение аргументов Biome.
func TestBuildArgs_Biome(t *testing.T) {
	prog := biomeLinter()

	// Dry-run всех файлов: biome check .
	args, ok := buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeDryRun, nil)
	if !ok {
		t.Fatal("biome must run for the all-code scope")
	}
	if got := strings.Join(args, " "); got != "check ." {
		t.Errorf("biome dry-run all args = %q, want %q", got, "check .")
	}

	// Fix-режим добавляет --write.
	args, ok = buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeFix, nil)
	if !ok {
		t.Fatal("biome must run in fix mode for the all-code scope")
	}
	if got := strings.Join(args, " "); got != "check --write ." {
		t.Errorf("biome fix all args = %q, want %q", got, "check --write .")
	}

	// Dry-run с явными файлами.
	scope := Scope{Name: "changed", Files: []string{"src/a.ts", "src/b.js"}}
	args, ok = buildArgs(prog, scope, ModeDryRun, nil)
	if !ok {
		t.Fatal("biome must run when JS/TS files exist")
	}
	if got := strings.Join(args, " "); got != "check src/a.ts src/b.js" {
		t.Errorf("biome dry-run files args = %q, want %q", got, "check src/a.ts src/b.js")
	}

	// Без JS/TS-файлов программу не запускаем (пункт 5).
	noJS := Scope{Name: "changed", Files: []string{"main.py"}}
	if _, ok := buildArgs(prog, noJS, ModeDryRun, nil); ok {
		t.Error("biome must not run without JS/TS files in the changed scope")
	}
}

// TestBuildArgs_LintArgs проверяет, что пользовательские аргументы (lintArgs)
// добавляются в конец команды линтера: это позволяет пробросить специфичные
// для конкретного линтера флаги, например biome --max-diagnostics.
func TestBuildArgs_LintArgs(t *testing.T) {
	lintArgs := []string{"--max-diagnostics=none"}

	// Biome: пользовательские аргументы идут после путей.
	args, ok := buildArgs(biomeLinter(), Scope{Name: "changed", Files: []string{"src/a.ts"}}, ModeDryRun, lintArgs)
	if !ok {
		t.Fatal("biome must run when JS/TS files exist")
	}
	if got := strings.Join(args, " "); got != "check src/a.ts --max-diagnostics=none" {
		t.Errorf("biome lint args = %q, want %q", got, "check src/a.ts --max-diagnostics=none")
	}

	// Ruff: тот же проброс работает и для других линтеров.
	args, ok = buildArgs(ruffLinter(), Scope{Name: "changed", Files: []string{"src/a.py"}}, ModeDryRun, lintArgs)
	if !ok {
		t.Fatal("ruff must run when Python files exist")
	}
	if got := strings.Join(args, " "); got != "check src/a.py --max-diagnostics=none" {
		t.Errorf("ruff lint args = %q, want %q", got, "check src/a.py --max-diagnostics=none")
	}

	// Если подходящих файлов нет, линтер не запускается даже с lintArgs.
	if _, ok := buildArgs(biomeLinter(), Scope{Name: "changed", Files: []string{"main.py"}}, ModeDryRun, lintArgs); ok {
		t.Error("biome must not run without JS/TS files even with lint args")
	}
}

// TestBuildArgs_Ruff проверяет построение аргументов Ruff.
func TestBuildArgs_Ruff(t *testing.T) {
	prog := ruffLinter()

	// Dry-run всех файлов: ruff check .
	args, ok := buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeDryRun, nil)
	if !ok {
		t.Fatal("ruff must run for the all-code scope")
	}
	if got := strings.Join(args, " "); got != "check ." {
		t.Errorf("ruff dry-run all args = %q, want %q", got, "check .")
	}

	// Fix-режим добавляет --fix.
	args, ok = buildArgs(prog, Scope{Name: "all", kind: scopeAll}, ModeFix, nil)
	if !ok {
		t.Fatal("ruff must run in fix mode for the all-code scope")
	}
	if got := strings.Join(args, " "); got != "check --fix ." {
		t.Errorf("ruff fix all args = %q, want %q", got, "check --fix .")
	}

	// Dry-run с явными файлами.
	scope := Scope{Name: "changed", Files: []string{"src/a.py", "src/b.py"}}
	args, ok = buildArgs(prog, scope, ModeDryRun, nil)
	if !ok {
		t.Fatal("ruff must run when Python files exist")
	}
	if got := strings.Join(args, " "); got != "check src/a.py src/b.py" {
		t.Errorf("ruff dry-run files args = %q, want %q", got, "check src/a.py src/b.py")
	}

	// Без .py-файлов программу не запускаем (пункт 5).
	noPy := Scope{Name: "changed", Files: []string{"src/a.go"}}
	if _, ok := buildArgs(prog, noPy, ModeDryRun, nil); ok {
		t.Error("ruff must not run without Python files in the changed scope")
	}
}

// TestPhpStanRequiresPhp проверяет, что PHPStan зависит от php-рантайма.
func TestPhpStanRequiresPhp(t *testing.T) {
	prog := phpStanLinter(toolchain.NewPhp("8.3"))
	req := prog.Require()
	if len(req) != 1 || req[0].Name() != "php" {
		t.Errorf("phpstan require = %v, want php", req)
	}
}

// TestScopeConstructors проверяет конструкторы объёмов проверки.
func TestScopeConstructors(t *testing.T) {
	if s := ScopeAll(); s.Name != "all code" {
		t.Errorf("ScopeAll name = %q", s.Name)
	}
	s, err := ScopeCommits(2)
	if err != nil {
		t.Fatalf("ScopeCommits(2) error: %v", err)
	}
	if !strings.Contains(s.Name, "2 commits") {
		t.Errorf("ScopeCommits(2) name = %q", s.Name)
	}
	if _, err := ScopeCommits(4); err == nil {
		t.Error("ScopeCommits(4) должен возвращать ошибку, а не молча брать 1 коммит")
	}
}

// TestScopeDiff проверяет, что diff строится с существующей веткой,
// а несуществующая ветка приводит к ошибке, а не к проверке всего кода.
func TestScopeDiff(t *testing.T) {
	tmp := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(tmp, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	if err := gitRun(tmp, "checkout", "-q", "-b", "main"); err != nil {
		t.Fatalf("git checkout -b main: %v", err)
	}

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	scope, err := ScopeDiff("main")
	if err != nil {
		t.Fatalf("ScopeDiff(main) error: %v", err)
	}
	if !strings.Contains(scope.Name, "main") {
		t.Errorf("ScopeDiff(main) name = %q, want it to contain %q", scope.Name, "main")
	}

	if _, err := ScopeDiff("dev-no-such-branch"); err == nil {
		t.Error("ScopeDiff(missing branch) should return an error")
	}
}

// TestWalkProjectFiles проверяет обход файловой системы: файлы проекта
// собираются, а вендорские и служебные каталоги (VCS, IDE) пропускаются.
func TestWalkProjectFiles(t *testing.T) {
	tmp := t.TempDir()
	writeGoFile(t, filepath.Join(tmp, "main.go"))
	writeGoFile(t, filepath.Join(tmp, "internal", "a.go"))
	writeGoFile(t, filepath.Join(tmp, "vendor", "dep", "b.go"))
	writeGoFile(t, filepath.Join(tmp, "node_modules", "pkg", "c.js"))
	writeGoFile(t, filepath.Join(tmp, ".git", "hooks", "x.go"))

	got := walkProjectFiles(tmp)
	want := []string{
		filepath.Join(tmp, "internal", "a.go"),
		filepath.Join(tmp, "main.go"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("walkProjectFiles() = %v, want %v", got, want)
	}
}

// TestProjectFiles_NoGit проверяет, что вне git полный объём собирает файлы
// обходом файловой системы, а не возвращает пустой список.
func TestProjectFiles_NoGit(t *testing.T) {
	tmp := t.TempDir()
	// Запрещаем git подниматься выше временной директории: результат не
	// зависит от того, лежит ли сама временная папка внутри репозитория.
	t.Setenv("GIT_CEILING_DIRECTORIES", tmp)
	writeGoFile(t, filepath.Join(tmp, "main.go"))
	writeGoFile(t, filepath.Join(tmp, "internal", "a.go"))

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(old) }()

	got := projectFiles()
	want := []string{"internal/a.go", "main.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("projectFiles(no git) = %v, want %v", got, want)
	}
}

// TestScopeAll_NoGit проверяет, что полный объём вне git находит Go-модуль,
// поэтому golangci-lint запускается, а не пропускается.
func TestScopeAll_NoGit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", tmp)
	makeModule(t, tmp)
	writeGoFile(t, filepath.Join(tmp, "main.go"))

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(old) }()

	scope := ScopeAll()
	if len(scope.Files) == 0 {
		t.Fatal("ScopeAll() has no files outside git")
	}
	runs := goLintRuns(scope)
	if len(runs) != 1 || runs[0].Dir != tmp {
		t.Errorf("goLintRuns(ScopeAll outside git) = %+v, want one run in %q", runs, tmp)
	}
}

// TestScopeOptions_NoGit проверяет, что вне git предлагается только полный
// объём, а объёмы, требующие истории изменений, недоступны.
func TestScopeOptions_NoGit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", tmp)
	writeGoFile(t, filepath.Join(tmp, "main.go"))

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(old) }()

	options := scopeOptions()
	if len(options) != 1 || options[0].kind != scopeAll {
		t.Fatalf("scopeOptions() вне git = %+v, ожидался только scopeAll", options)
	}

	// Объёмы, требующие git-истории, вне репозитория недоступны.
	if _, err := ScopeChanged(); err == nil {
		t.Error("ScopeChanged() вне git должна возвращать ошибку")
	}
	if _, err := ScopeCommits(1); err == nil {
		t.Error("ScopeCommits() вне git должна возвращать ошибку")
	}
	if _, err := ScopeDiff("main"); err == nil {
		t.Error("ScopeDiff() вне git должна возвращать ошибку")
	}

	// Полный объём вне git остаётся рабочим и находит файлы в папке.
	if scope := ScopeAll(); len(scope.Files) == 0 {
		t.Error("ScopeAll() вне git не нашёл файлов")
	}
	if scope := ScopeDefault(); scope.kind != scopeAll {
		t.Errorf("ScopeDefault() вне git kind = %d, ожидался scopeAll", scope.kind)
	}
}

// TestScopeOptionsForAI_NoGit проверяет, что вне git у AI-ревью нет
// доступных объёмов: изменений нет, предлагать нечего.
func TestScopeOptionsForAI_NoGit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", tmp)

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(old) }()

	if options := scopeOptionsForAI(); len(options) != 0 {
		t.Errorf("scopeOptionsForAI() вне git = %+v, ожидался пустой список", options)
	}
	if _, err := promptScopeForAI(false, 0); err == nil {
		t.Error("promptScopeForAI() вне git должна возвращать ошибку")
	}
}

// TestGetChanges проверяет, что GetChanges возвращает нужный текст:
// для изменённых файлов — полный код файлов, для остальных — diff.
func TestGetChanges(t *testing.T) {
	// Scope "changed files" (kind == scopeFiles) возвращает полный код файлов.
	files := Scope{
		Name:        "changed files",
		Changes:     "diff-text",
		FileChanges: "full-file-code",
		kind:        scopeFiles,
	}
	if got := files.GetChanges(); got != "full-file-code" {
		t.Errorf("GetChanges for scopeFiles = %q, want %q", got, "full-file-code")
	}

	// Обычный scope возвращает diff (текст изменений).
	changed := Scope{
		Name:    "changed code",
		Changes: "diff-text",
		kind:    scopeChanged,
	}
	if got := changed.GetChanges(); got != "diff-text" {
		t.Errorf("GetChanges for scopeChanged = %q, want %q", got, "diff-text")
	}
}

// TestMakeScope_FileChangesOnlyForScopeFiles проверяет, что полное содержимое
// файлов вычисляется только для вида "изменённые файлы": остальным видам
// на ревью уходит текст изменений, поэтому файлы не читаются (это избавляет
// меню выбора объёма от лишней работы и от промежуточных сообщений о
// пропущенных бинарных файлах).
func TestMakeScope_FileChangesOnlyForScopeFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	changed := makeScope(scopeChanged, "changed", []string{file}, "diff")
	if changed.FileChanges != "" {
		t.Errorf("makeScope(scopeChanged).FileChanges = %q, want empty", changed.FileChanges)
	}

	files := makeScope(scopeFiles, "files", []string{file}, "diff")
	if !strings.Contains(files.FileChanges, "main.go") {
		t.Errorf("makeScope(scopeFiles).FileChanges should contain file, got: %q", files.FileChanges)
	}
}

// TestGoDirArgs проверяет, что goDirArgs отбрасывает директории без Go-файлов
// (включая корневую "." и несуществующие), оставляя только Go-пакеты.
func TestGoDirArgs(t *testing.T) {
	// Директория с .go-файлом проходит фильтр.
	withGo := filepath.Join(t.TempDir(), "pkg")
	if err := os.MkdirAll(withGo, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(withGo, "a.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Директория только с не-Go файлом — отбрасывается.
	noGo := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(noGo, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(noGo, "readme.md"), []byte("# docs\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing")

	got := goDirArgs([]string{noGo, withGo, missing})
	if len(got) != 1 || got[0] != withGo {
		t.Errorf("goDirArgs = %v, want [%s]", got, withGo)
	}

	// Пустой список возвращает пустой результат (buildArgs подставит ./...).
	if got := goDirArgs(nil); len(got) != 0 {
		t.Errorf("goDirArgs(nil) = %v, want empty", got)
	}

	// Только несуществующие/пустые директории — тоже пусто.
	if got := goDirArgs([]string{missing, noGo}); len(got) != 0 {
		t.Errorf("goDirArgs(no go dirs) = %v, want empty", got)
	}
}

// TestIsVendorPath проверяет распознавание путей внутри каталогов вендоров.
func TestIsVendorPath(t *testing.T) {
	vendor := []string{
		"vendor/github.com/pkg/errors/errors.go",
		"vendor/foo/bar.go",
		"src/vendor/a.go",
		"node_modules/lodash/index.js",
		"app/node_modules/pkg/main.ts",
		"venv/lib/python/site.py",
		".venv/bin/pip",
		"Pods/AFNetworking/AFNetworking.h",
		"bower_components/jquery/dist/jquery.js",
		"third_party/protobuf/foo.pb.go",
		"lib/site-packages/requests/api.py",
		"src/__pycache__/mod.cpython-311.pyc",
	}
	for _, p := range vendor {
		if !isVendorPath(p) {
			t.Errorf("isVendorPath(%q) = false, want true", p)
		}
	}

	notVendor := []string{
		"src/main.go",
		"cmd/dev/main.go",
		"README.md",
		"internal/pkg/core.go",
		"dist-not-vendor/file.txt", // имя начинается с "dist", но это не каталог dist
	}
	for _, p := range notVendor {
		if isVendorPath(p) {
			t.Errorf("isVendorPath(%q) = true, want false", p)
		}
	}
}

// TestFilterVendor проверяет, что filterVendor отбрасывает файлы из папок
// вендоров, сохраняя остальные.
func TestFilterVendor(t *testing.T) {
	input := []string{
		"src/main.go",
		"vendor/github.com/pkg/errors/errors.go",
		"cmd/dev/main.go",
		"node_modules/lodash/index.js",
		"internal/pkg/core.go",
		"venv/bin/activate",
	}
	got := filterVendor(input)
	want := []string{
		"src/main.go",
		"cmd/dev/main.go",
		"internal/pkg/core.go",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filterVendor = %v, want %v", got, want)
	}
}

// TestDiffPathArgs проверяет построение аргументов diff для списка путей:
// добавляется разделитель "--" перед путями; пустой список даёт nil.
func TestDiffPathArgs(t *testing.T) {
	if got := diffPathArgs(nil); got != nil {
		t.Errorf("diffPathArgs(nil) = %v, want nil", got)
	}
	if got := diffPathArgs([]string{}); got != nil {
		t.Errorf("diffPathArgs(empty) = %v, want nil", got)
	}

	got := diffPathArgs([]string{"src/a.go", "cmd/main.go"})
	want := []string{"--", "src/a.go", "cmd/main.go"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diffPathArgs = %v, want %v", got, want)
	}
}

// gitRun запускает git-команду в заданной директории и возвращает ошибку.
func gitRun(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd.Run()
}

// writeFile создаёт файл (и каталоги) и записывает содержимое.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestBuildScope_FiltersVendorDiff проверяет, что изменённый файл внутри
// папки вендора исключается из scope как из списка файлов, так и из diff.
func TestBuildScope_FiltersVendorDiff(t *testing.T) {
	tmp := t.TempDir()

	// Инициализируем git-репозиторий.
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(tmp, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	// Создаём и коммитим два файла: обычный и внутри vendor.
	writeFile(t, filepath.Join(tmp, "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(tmp, "vendor", "dep", "dep.go"), "package dep\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	// Вносим изменения в оба файла.
	writeFile(t, filepath.Join(tmp, "main.go"), "package main\n\nfunc main() { println(\"hi\") }\n")
	writeFile(t, filepath.Join(tmp, "vendor", "dep", "dep.go"), "package dep\n\n// vendor change\n")

	// Переключаем рабочую директорию на временный репозиторий и обязательно
	// восстанавливаем исходную после теста.
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	scope := buildScope(scopeOption{kind: scopeChanged})

	// Файл вендора не должен попасть в список файлов.
	for _, f := range scope.Files {
		if isVendorPath(f) {
			t.Errorf("scope.Files содержит вендорный файл: %q", f)
		}
	}
	// Текст изменений не должен содержать упоминание вендорного файла.
	if strings.Contains(scope.Changes, "vendor/dep/dep.go") {
		t.Errorf("scope.Changes не должен содержать diff вендорного файла:\n%s", scope.Changes)
	}
	// Обычный файл должен остаться в списке.
	if len(scope.Files) == 0 {
		t.Fatal("scope.Files пуст, ожидался как минимум main.go")
	}
}

// TestScopeFilesWithExt проверяет, что метод FilesWithExt возвращает только
// файлы Scope с одним из переданных расширений (без учёта регистра).
func TestScopeFilesWithExt(t *testing.T) {
	s := Scope{Files: []string{"src/a.php", "web/app.ts", "lib/b.php", "lib/c.py"}}

	if got := s.FilesWithExt(".php"); !reflect.DeepEqual(got, []string{"src/a.php", "lib/b.php"}) {
		t.Errorf("FilesWithExt(.php) = %v", got)
	}

	// Несколько расширений и нечувствительность к регистру.
	if got := s.FilesWithExt(".TS", ".PY"); !reflect.DeepEqual(got, []string{"web/app.ts", "lib/c.py"}) {
		t.Errorf("FilesWithExt(.TS,.PY) = %v", got)
	}

	// Нет совпадений — пустой результат (fallback на "." происходит в buildArgs).
	if got := s.FilesWithExt(".go"); len(got) != 0 {
		t.Errorf("FilesWithExt(.go) = %v, want empty", got)
	}
}

// TestBuildScope_AllCodeExcludesVendor проверяет, что полный анализ (scopeAll)
// сразу собирает Files и Dirs проекта, исключая каталоги вендоров.
func TestBuildScope_AllCodeExcludesVendor(t *testing.T) {
	tmp := t.TempDir()

	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(tmp, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	writeFile(t, filepath.Join(tmp, "src", "app.php"), "<?php\n")
	writeFile(t, filepath.Join(tmp, "tests", "T.php"), "<?php\n")
	writeFile(t, filepath.Join(tmp, "vendor", "dep", "vendor.php"), "<?php\n")
	writeFile(t, filepath.Join(tmp, "README.md"), "# readme\n")

	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	scope := buildScope(scopeOption{kind: scopeAll})

	if scope.Name != "all code" {
		t.Errorf("scopeAll name = %q, want %q", scope.Name, "all code")
	}

	// Вендорные файлы не должны попасть в список.
	for _, f := range scope.Files {
		if isVendorPath(f) {
			t.Errorf("scopeAll содержит вендорный файл: %q", f)
		}
	}

	// Исходные файлы должны присутствовать.
	for _, want := range []string{"src/app.php", "tests/T.php"} {
		found := false
		for _, f := range scope.Files {
			if f == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("scope.Files не содержит %q: %v", want, scope.Files)
		}
	}

	// Dirs должны быть заполнены исходными директориями.
	for _, want := range []string{"src", "tests"} {
		found := false
		for _, d := range scope.Dirs {
			if d == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("scope.Dirs не содержит %q: %v", want, scope.Dirs)
		}
	}
}

// TestLanguagesInFiles проверяет определение языков по расширениям файлов:
// index.ts -> javascript, script.php -> php, а style.css исключается (для него
// проверок нет). Порядок языков фиксированный.
func TestLanguagesInFiles(t *testing.T) {
	got := languagesInFiles([]string{"index.ts", "script.php", "style.css"})
	want := []string{"php", "javascript"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("languagesInFiles = %v, want %v", got, want)
	}

	// Только неподдерживаемые расширения — пусто.
	if got := languagesInFiles([]string{"style.css", "README.md"}); len(got) != 0 {
		t.Errorf("languagesInFiles(css/md) = %v, want empty", got)
	}

	// Пустой список — пусто.
	if got := languagesInFiles(nil); len(got) != 0 {
		t.Errorf("languagesInFiles(nil) = %v, want empty", got)
	}

	// Мультиязычный набор: go, python.
	got = languagesInFiles([]string{"a.py", "b.go", "c.php"})
	want = []string{"go", "php", "python"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("languagesInFiles multi = %v, want %v", got, want)
	}
}

// TestExistingFiles проверяет, что existingFiles оставляет только файлы,
// существующие на диске (удалённые из git отбрасываются).
func TestExistingFiles(t *testing.T) {
	tmp := t.TempDir()
	alive := filepath.Join(tmp, "alive.go")
	if err := os.WriteFile(alive, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	missing := filepath.Join(tmp, "missing.go")

	got := existingFiles([]string{alive, missing})
	if !reflect.DeepEqual(got, []string{alive}) {
		t.Errorf("existingFiles = %v, want [%s]", got, alive)
	}
}

// TestBuildScope_DeletedFilesFiltered проверяет, что удалённый из рабочей
// копии файл не попадает в scope.Files (линтеры не пытаются его проверять),
// но текст изменений всё равно содержит diff этого файла.
func TestBuildScope_DeletedFilesFiltered(t *testing.T) {
	tmp := t.TempDir()

	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(tmp, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	writeFile(t, filepath.Join(tmp, "main.go"), "package main\nfunc main() {}\n")
	writeFile(t, filepath.Join(tmp, "old.go"), "package main\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	// Удаляем old.go из рабочей копии и меняем main.go.
	if err := os.Remove(filepath.Join(tmp, "old.go")); err != nil {
		t.Fatalf("remove old.go: %v", err)
	}
	writeFile(t, filepath.Join(tmp, "main.go"), "package main\n\nfunc main() { println(\"hi\") }\n")

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	scope := buildScope(scopeOption{kind: scopeChanged})

	for _, f := range scope.Files {
		if f == "old.go" {
			t.Errorf("удалённый файл не должен попадать в scope.Files: %v", scope.Files)
		}
	}
	if len(scope.Files) == 0 {
		t.Fatal("scope.Files пуст, ожидался main.go")
	}
	// Дифф удалённого файла сохраняется в тексте изменений.
	if !strings.Contains(scope.Changes, "old.go") {
		t.Errorf("diff удалённого файла должен остаться в тексте изменений:\n%s", scope.Changes)
	}
}

// TestCodeExtensionsFor проверяет единый источник кодовых расширений:
// язык определяется detector.LintLanguageByExtension, а цели для линтеров
// берутся только из codeExtensionsFor.
func TestCodeExtensionsFor(t *testing.T) {
	got := codeExtensionsFor("javascript")
	want := []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("codeExtensionsFor(javascript) = %v, want %v", got, want)
	}

	if got := codeExtensionsFor("go"); !reflect.DeepEqual(got, []string{".go"}) {
		t.Errorf("codeExtensionsFor(go) = %v", got)
	}
	if got := codeExtensionsFor("php"); !reflect.DeepEqual(got, []string{".php"}) {
		t.Errorf("codeExtensionsFor(php) = %v", got)
	}
	if got := codeExtensionsFor("python"); !reflect.DeepEqual(got, []string{".py"}) {
		t.Errorf("codeExtensionsFor(python) = %v", got)
	}
	if got := codeExtensionsFor("ruby"); got != nil {
		t.Errorf("codeExtensionsFor(ruby) = %v, want nil", got)
	}
}

// TestScopeFileHint проверяет подсказку с количеством файлов для статической
// проверки: для двух изменённых файлов — "2 files", для scopeAll подсказки нет.
func TestScopeFileHint(t *testing.T) {
	tmp := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(tmp, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n")
	writeFile(t, filepath.Join(tmp, "b.go"), "package b\n")
	writeFile(t, filepath.Join(tmp, "c.go"), "package c\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	// Изменяем два файла из трёх.
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n\n// change\n")
	writeFile(t, filepath.Join(tmp, "b.go"), "package b\n\n// change\n")

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	if got := scopeFileHint(scopeOption{kind: scopeChanged}); got != "2 files" {
		t.Errorf("scopeFileHint(scopeChanged) = %q, want %q", got, "2 files")
	}
	if got := scopeFileHint(scopeOption{kind: scopeAll}); got != "" {
		t.Errorf("scopeFileHint(scopeAll) = %q, want empty", got)
	}
}
