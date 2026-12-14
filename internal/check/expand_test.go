package check

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dev/internal/ai"
	"dev/internal/i18n"
)

// writeTempFile создаёт файл с заданным содержимым и возвращает его
// абсолютный путь. Абсолютный путь позволяет строить diff в тестах
// без изменения рабочей директории процесса.
func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// diffForFile формирует минимальный unified diff для одного файла.
func diffForFile(path, hunk string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"--- a/" + path + "\n" +
		"+++ b/" + path + "\n" +
		hunk
}

func TestParseChangedLines(t *testing.T) {
	diff := "diff --git a/foo.go b/foo.go\n" +
		"--- a/foo.go\n" +
		"+++ b/foo.go\n" +
		"@@ -1,3 +1,4 @@\n" +
		" package foo\n" +
		"+// changed\n" +
		" func a() {\n" +
		" }\n"

	got := parseChangedLines(diff)
	if len(got) != 1 {
		t.Fatalf("files = %d, want 1", len(got))
	}
	if got[0].path != "foo.go" {
		t.Errorf("path = %q, want foo.go", got[0].path)
	}
	want := []int{2}
	if len(got[0].lines) != len(want) || got[0].lines[0] != want[0] {
		t.Errorf("lines = %v, want %v", got[0].lines, want)
	}
}

func TestParseChangedLinesSkipsDeletedFile(t *testing.T) {
	diff := "diff --git a/gone.go b/gone.go\n" +
		"--- a/gone.go\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-package gone\n"

	if got := parseChangedLines(diff); len(got) != 0 {
		t.Errorf("files = %v, want none for deleted file", got)
	}
}

func TestFunctionBoundsGoBraces(t *testing.T) {
	lines := []string{
		"package foo",
		"",
		"func a() {",
		"\tx := 1",
		"}",
		"",
		"func b() {",
		"\ty := 2",
		"}",
	}

	start, end := functionBounds(lines, 3)
	if start != 2 || end != 4 {
		t.Errorf("bounds for line 3 = %d..%d, want 2..4", start, end)
	}

	start, end = functionBounds(lines, 7)
	if start != 6 || end != 8 {
		t.Errorf("bounds for line 7 = %d..%d, want 6..8", start, end)
	}
}

func TestFunctionBoundsPythonIndent(t *testing.T) {
	lines := []string{
		"def a():",
		"    x = 1",
		"",
		"def b():",
		"    y = 2",
	}

	start, end := functionBounds(lines, 1)
	if start != 0 {
		t.Errorf("start = %d, want 0", start)
	}
	if end < 1 || end > 2 {
		t.Errorf("end = %d, want 1..2", end)
	}
}

func TestExpandChangesToFunctionsAddsWholeFunction(t *testing.T) {
	path := writeTempFile(t, "sample.go", "package foo\n\nfunc a() {\n\tx := 2\n}\n\nfunc b() {\n\ty := 2\n}\n")
	base := diffForFile(path,
		"@@ -2,5 +2,5 @@\n"+
			" \n"+
			" func a() {\n"+
			"-	 x := 1\n"+
			"+	 x := 2\n"+
			" }\n")

	budget := len([]rune(base)) + 500
	res := expandChangesToFunctions(base, budget)
	if res.addedFunctions != 1 {
		t.Fatalf("addedFunctions = %d, want 1", res.addedFunctions)
	}
	if res.reduced || res.truncated {
		t.Errorf("reduced = %v, truncated = %v, want false and false", res.reduced, res.truncated)
	}
	if !strings.Contains(res.text, "func a() {") || !strings.Contains(res.text, "x := 2") {
		t.Errorf("expanded text does not contain whole function a:\n%s", res.text)
	}
	if !strings.Contains(res.text, "function context") {
		t.Errorf("expanded text has no context header:\n%s", res.text)
	}
	if !strings.Contains(res.text, "3| func a() {") {
		t.Errorf("expanded text has no line numbers:\n%s", res.text)
	}
}

func TestExpandChangesToFunctionsRespectsBudget(t *testing.T) {
	path := writeTempFile(t, "sample.go", "package foo\n\nfunc a() {\n\tx := 2\n}\n")
	base := diffForFile(path,
		"@@ -2,3 +2,3 @@\n"+
			" \n"+
			"-	 x := 1\n"+
			"+	 x := 2\n")

	res := expandChangesToFunctions(base, len([]rune(base)))
	if res.addedFunctions != 0 {
		t.Errorf("addedFunctions = %d, want 0 when budget equals base size", res.addedFunctions)
	}
	if res.reduced {
		t.Errorf("reduced = true, want false when budget equals base size")
	}
	if res.text != base {
		t.Errorf("text changed despite zero budget")
	}
}

func TestExpandChangesToFunctionsMergesSameFunction(t *testing.T) {
	path := writeTempFile(t, "sample.go", "package foo\n\nfunc a() {\n\tx := 2\n\ty := 3\n\tz := 4\n}\n")
	base := diffForFile(path,
		"@@ -3,5 +3,5 @@\n"+
			" func a() {\n"+
			"-\tx := 1\n"+
			"+\tx := 2\n"+
			" \ty := 3\n"+
			"-\tz := 3\n"+
			"+\tz := 4\n"+
			" }\n")

	res := expandChangesToFunctions(base, len([]rune(base))+1000)
	if res.addedFunctions != 1 {
		t.Fatalf("addedFunctions = %d, want 1 (two changes in one function)", res.addedFunctions)
	}
	if strings.Count(res.text, "function context") != 1 {
		t.Errorf("expected exactly one function block:\n%s", res.text)
	}
}

// TestExpandChangesToFunctionsPartialCoverage проверяет, что при нехватке
// бюджета расширяется только часть функций: addedFunctions меньше
// totalFunctions, а neededBudget превышает бюджет.
func TestExpandChangesToFunctionsPartialCoverage(t *testing.T) {
	var b strings.Builder
	b.WriteString("package foo\n\nfunc a() {\n\tx := 2\n}\n\nfunc b() {\n\ty := 2\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "\tz%d := %d\n", i, i)
	}
	b.WriteString("}\n")
	path := writeTempFile(t, "sample.go", b.String())

	base := diffForFile(path,
		"@@ -2,7 +2,7 @@\n"+
			" \n"+
			" func a() {\n"+
			"-	 x := 1\n"+
			"+	 x := 2\n"+
			" }\n"+
			" \n"+
			" func b() {\n"+
			"-	 y := 1\n"+
			"+	 y := 2\n")

	budget := len([]rune(base)) + 300
	res := expandChangesToFunctions(base, budget)
	if res.totalFunctions != 2 {
		t.Fatalf("totalFunctions = %d, want 2", res.totalFunctions)
	}
	if res.addedFunctions != 1 {
		t.Fatalf("addedFunctions = %d, want 1 (only the small function fits)", res.addedFunctions)
	}
	if res.neededBudget <= budget {
		t.Errorf("neededBudget = %d, want > budget %d", res.neededBudget, budget)
	}
	if strings.Count(res.text, "function context") != 1 {
		t.Errorf("expected exactly one function block, got %d:\n%s", strings.Count(res.text, "function context"), res.text)
	}
	if !strings.Contains(res.text, "3| func a() {") {
		t.Errorf("small function must be expanded:\n%s", res.text)
	}
	if strings.Contains(res.text, "7| func b() {") {
		t.Errorf("large function must be skipped by budget:\n%s", res.text)
	}
}

func TestExpandChangesToFunctionsNonDiff(t *testing.T) {
	const text = "just some code without a diff"
	res := expandChangesToFunctions(text, 1000)
	if res.addedFunctions != 0 {
		t.Errorf("addedFunctions = %d, want 0 for non-diff text", res.addedFunctions)
	}
	if res.reduced || res.truncated {
		t.Errorf("reduced = %v, truncated = %v, want false and false", res.reduced, res.truncated)
	}
	if res.text != text {
		t.Errorf("text = %q, want unchanged", res.text)
	}
}

// TestExpandChangesToFunctionsTruncates проверяет, что текст, не помещающийся
// в бюджет даже после сокращения, обрезается и помечается как обрезанный.
func TestExpandChangesToFunctionsTruncates(t *testing.T) {
	text := strings.Repeat("x", 500)
	res := expandChangesToFunctions(text, 100)
	if !res.truncated {
		t.Errorf("truncated = false, want true for oversized text")
	}
	if res.reduced {
		t.Errorf("reduced = true, want false for non-diff text")
	}
	if got := len([]rune(res.text)); got != 100 {
		t.Errorf("text length = %d, want 100", got)
	}
}

// TestDropNonCodeFiles проверяет, что секции diff с не кодовыми файлами
// (например .md) удаляются целиком, а секции с кодом остаются.
func TestDropNonCodeFiles(t *testing.T) {
	diff := "diff --git a/main.go b/main.go\n" +
		"--- a/main.go\n" +
		"+++ b/main.go\n" +
		"@@ -1 +1 @@\n" +
		"-old\n" +
		"+new\n" +
		"diff --git a/README.md b/README.md\n" +
		"--- a/README.md\n" +
		"+++ b/README.md\n" +
		"@@ -1 +1 @@\n" +
		"-doc\n" +
		"+docs\n"

	got := dropNonCodeFiles(diff)
	if !strings.Contains(got, "main.go") {
		t.Errorf("code file must be kept:\n%s", got)
	}
	if strings.Contains(got, "README.md") {
		t.Errorf("non-code file must be dropped:\n%s", got)
	}
}

// TestDropContextLines проверяет, что контекстные строки diff удаляются,
// а заголовки и строки изменений сохраняются.
func TestDropContextLines(t *testing.T) {
	diff := "diff --git a/main.go b/main.go\n" +
		"--- a/main.go\n" +
		"+++ b/main.go\n" +
		"@@ -1,3 +1,3 @@\n" +
		" context\n" +
		"-old\n" +
		"+new\n" +
		" tail\n"

	got := dropContextLines(diff)
	if strings.Contains(got, " context") || strings.Contains(got, " tail") {
		t.Errorf("context lines must be dropped:\n%s", got)
	}
	for _, want := range []string{"--- a/main.go", "+++ b/main.go", "@@ -1,3 +1,3 @@", "-old", "+new"} {
		if !strings.Contains(got, want) {
			t.Errorf("dropContextLines must keep %q:\n%s", want, got)
		}
	}
}

// TestDropEditedRemovedLines проверяет, что строки удалений рядом с
// добавлениями (замены) удаляются, а чистые удаления сохраняются.
func TestDropEditedRemovedLines(t *testing.T) {
	diff := "diff --git a/main.go b/main.go\n" +
		"--- a/main.go\n" +
		"+++ b/main.go\n" +
		"@@ -1,4 +1,3 @@\n" +
		"-edited old\n" +
		"+edited new\n" +
		"-pure deletion\n"

	got := dropEditedRemovedLines(diff)
	if strings.Contains(got, "-edited old") {
		t.Errorf("removed line paired with an addition must be dropped:\n%s", got)
	}
	if !strings.Contains(got, "+edited new") {
		t.Errorf("added line must be kept:\n%s", got)
	}
	if !strings.Contains(got, "-pure deletion") {
		t.Errorf("pure deletion must be kept at this step:\n%s", got)
	}
}

// TestDropRemovedLines проверяет, что удаляются все строки удалений, кроме
// заголовков файлов '--- '.
func TestDropRemovedLines(t *testing.T) {
	diff := "diff --git a/main.go b/main.go\n" +
		"--- a/main.go\n" +
		"+++ b/main.go\n" +
		"@@ -1,3 +1,2 @@\n" +
		" context\n" +
		"-old\n" +
		"+new\n" +
		"-gone\n"

	got := dropRemovedLines(diff)
	if strings.Contains(got, "-old") || strings.Contains(got, "-gone") {
		t.Errorf("all removed lines must be dropped:\n%s", got)
	}
	for _, want := range []string{"--- a/main.go", "+++ b/main.go", " context", "+new"} {
		if !strings.Contains(got, want) {
			t.Errorf("dropRemovedLines must keep %q:\n%s", want, got)
		}
	}
}

// TestExpandChangesToFunctionsReducesDiffWhenTight проверяет, что при нехватке
// бюджета diff сокращается: не кодовые файлы удаляются, а добавленные строки
// кода сохраняются.
func TestExpandChangesToFunctionsReducesDiffWhenTight(t *testing.T) {
	goDiff := "diff --git a/main.go b/main.go\n" +
		"--- a/main.go\n" +
		"+++ b/main.go\n" +
		"@@ -1,2 +1,2 @@\n" +
		" context\n" +
		"-old\n" +
		"+new\n"
	mdDiff := "diff --git a/README.md b/README.md\n" +
		"--- a/README.md\n" +
		"+++ b/README.md\n" +
		"@@ -1 +1 @@\n" +
		"-doc\n" +
		"+docs\n"

	res := expandChangesToFunctions(goDiff+mdDiff, len([]rune(goDiff))+1)
	if !res.reduced {
		t.Errorf("reduced = false, want true when budget is tight")
	}
	if strings.Contains(res.text, "README.md") {
		t.Errorf("non-code file must be dropped when budget is tight:\n%s", res.text)
	}
	if !strings.Contains(res.text, "+new") {
		t.Errorf("added code line must be preserved:\n%s", res.text)
	}
}

// TestScopeSizeHintForAI_ExpandsToFunctions проверяет, что подсказка меню
// при включённом расширении показывает размер текста вместе с добавленными
// функциями, а без расширения — размер базового diff.
func TestScopeSizeHintForAI_ExpandsToFunctions(t *testing.T) {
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

	original := "package main\n\nfunc main() {\n\tx := 1\n\t_ = x\n}\n"
	writeFile(t, filepath.Join(tmp, "main.go"), original)
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	writeFile(t, filepath.Join(tmp, "main.go"), strings.Replace(original, "x := 1", "x := 2", 1))

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	opt := scopeOption{kind: scopeChanged}
	base := scopeSizeHintForAI(false, ai.MaxReviewTotalChars)(opt)
	expanded := scopeSizeHintForAI(true, ai.MaxReviewTotalChars)(opt)

	if base == "" {
		t.Fatal("base hint is empty")
	}
	if expanded == base {
		t.Errorf("expanded hint = %q, want a larger size than base %q", expanded, base)
	}
}

// TestChangedDiffTextIncludesUntracked проверяет, что новые файлы попадают
// в текст ревью, даже если они не добавлены в git.
func TestChangedDiffTextIncludesUntracked(t *testing.T) {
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
	writeFile(t, filepath.Join(tmp, "main.go"), "package main\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	writeFile(t, filepath.Join(tmp, "new.go"), "package main\n\nfunc New() {}\n")

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	text := changedDiffText([]string{"new.go"})
	if !strings.Contains(text, "func New() {}") {
		t.Errorf("changedDiffText does not include untracked file content:\n%s", text)
	}
	if !strings.Contains(text, "new file") {
		t.Errorf("changedDiffText has no new-file marker:\n%s", text)
	}
}

// TestDiffBranchTextIncludesUntracked проверяет, что при сравнении с веткой
// в ревью попадают незакоммиченные новые файлы: иначе локальная работа,
// не добавленная в git, терялась бы из проверки ветки.
func TestDiffBranchTextIncludesUntracked(t *testing.T) {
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
	writeFile(t, filepath.Join(tmp, "main.go"), "package main\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	// Отдельная ветка для сравнения: не зависим от имени ветки по умолчанию.
	if err := gitRun(tmp, "checkout", "-q", "-b", "base"); err != nil {
		t.Fatalf("git checkout -b base: %v", err)
	}
	writeFile(t, filepath.Join(tmp, "new.go"), "package main\n\nfunc New() {}\n")

	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(oldDir) }()

	files := diffWithBranch("base")
	if !slices.Contains(files, "new.go") {
		t.Errorf("diffWithBranch(base) = %v, want it to include new.go", files)
	}

	text := diffBranchText("base", files)
	if !strings.Contains(text, "func New() {}") {
		t.Errorf("diffBranchText(base) does not include untracked file content:\n%s", text)
	}
	if !strings.Contains(text, "new file") {
		t.Errorf("diffBranchText(base) has no new-file marker:\n%s", text)
	}
}

// initGitRepo создаёт пустой git-репозиторий с настроенным пользователем.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if err := gitRun(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
}

// chdirTemp переходит в dir и возвращает прежнюю рабочую директорию.
func chdirTemp(t *testing.T, dir string) string {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	return old
}

// optionKinds возвращает типы вариантов объёма.
func optionKinds(options []scopeOption) []scopeKind {
	kinds := make([]scopeKind, 0, len(options))
	for _, o := range options {
		kinds = append(kinds, o.kind)
	}
	return kinds
}

// optionLabels возвращает названия вариантов объёма.
func optionLabels(options []scopeOption) []string {
	labels := make([]string, 0, len(options))
	for _, o := range options {
		labels = append(labels, o.label)
	}
	return labels
}

// TestBranchOptionsSkipsCurrentBranch проверяет, что вариант сравнения
// с текущей веткой не показывается: сравнивать ветку саму с собой нечего.
func TestBranchOptionsSkipsCurrentBranch(t *testing.T) {
	tmp := t.TempDir()
	initGitRepo(t, tmp)
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	oldDir := chdirTemp(t, tmp)
	defer func() { _ = os.Chdir(oldDir) }()

	current := currentBranch()
	if current == "" {
		t.Fatal("currentBranch() пуста внутри git-репозитория")
	}
	// Создаём ещё одну базовую ветку, отличную от текущей.
	other := ""
	for _, b := range baseBranchCandidates {
		if b != current {
			other = b
			break
		}
	}
	if other == "" {
		t.Fatalf("нет базовой ветки-кандидата кроме текущей %q", current)
	}
	if err := gitRun(tmp, "branch", other); err != nil {
		t.Fatalf("git branch %s: %v", other, err)
	}

	var branches []string
	for _, o := range branchOptions() {
		branches = append(branches, o.branch)
	}
	if slices.Contains(branches, current) {
		t.Errorf("branchOptions() включает текущую ветку %q: %v", current, branches)
	}
	if !slices.Contains(branches, other) {
		t.Errorf("branchOptions() не содержит %q: %v", other, branches)
	}
}

// TestScopeOptionsForAIHideChangedWithoutChanges проверяет, что при отсутствии
// незакоммиченных изменений варианты изменённого кода скрыты, а названия
// коммитов не содержат префикса "Changed code".
func TestScopeOptionsForAIHideChangedWithoutChanges(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })

	tmp := t.TempDir()
	initGitRepo(t, tmp)
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	oldDir := chdirTemp(t, tmp)
	defer func() { _ = os.Chdir(oldDir) }()

	options := scopeOptionsForAI()
	kinds := optionKinds(options)
	if slices.Contains(kinds, scopeChanged) || slices.Contains(kinds, scopeFiles) {
		t.Errorf("scopeOptionsForAI() показывает варианты изменённого кода без изменений: %v", kinds)
	}
	labels := optionLabels(options)
	if !slices.Contains(labels, "1 commit") {
		t.Errorf("commit1 label без изменений = %v, ожидался %q", labels, "1 commit")
	}
	for _, label := range labels {
		if strings.Contains(label, "Changed code") {
			t.Errorf("label %q содержит %q без изменений", label, "Changed code")
		}
	}
}

// TestScopeOptionsForAIShowChangedWithChanges проверяет, что при наличии
// незакоммиченных изменений варианты изменённого кода и префикс в названиях
// коммитов возвращаются.
func TestScopeOptionsForAIShowChangedWithChanges(t *testing.T) {
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang("") })

	tmp := t.TempDir()
	initGitRepo(t, tmp)
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n")
	if err := gitRun(tmp, "add", "."); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if err := gitRun(tmp, "commit", "-qm", "init"); err != nil {
		t.Fatalf("git commit: %v", err)
	}
	writeFile(t, filepath.Join(tmp, "a.go"), "package a\n\nvar X = 1\n")

	oldDir := chdirTemp(t, tmp)
	defer func() { _ = os.Chdir(oldDir) }()

	options := scopeOptionsForAI()
	kinds := optionKinds(options)
	if !slices.Contains(kinds, scopeChanged) || !slices.Contains(kinds, scopeFiles) {
		t.Errorf("scopeOptionsForAI() не показывает варианты изменённого кода при наличии изменений: %v", kinds)
	}
	labels := optionLabels(options)
	if !slices.Contains(labels, "Changed code + 1 commit") {
		t.Errorf("commit1 label с изменениями = %v, ожидался %q", labels, "Changed code + 1 commit")
	}
}
