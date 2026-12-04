package flow

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"dev/internal/i18n"
	"dev/internal/prompt"
)

const (
	// DefaultDays — период по умолчанию для показа последних веток.
	DefaultDays = 30
	// recentLimit — максимальное число веток в списке выбора.
	recentLimit = 20
)

// CopyChanges определяет, что переносить в новую ветку в режиме copy.
type CopyChanges int

const (
	// CopyUncommitted переносит только незакоммиченные изменения.
	CopyUncommitted CopyChanges = iota
	// CopyAll переносит коммиты текущей ветки и незакоммиченные изменения.
	CopyAll
)

// Options — параметры запуска сценария flow.
// Branch задан — сценарий работает без вопросов о ветке.
type Options struct {
	Branch string
	From   string
	Days   int
	In     io.Reader
}

// CopyOptions — параметры сценария flow copy.
type CopyOptions struct {
	Options
	Changes CopyChanges
}

// MoveOptions — параметры сценария flow move. От copy отличается тем, что
// после переноса предыдущая ветка может быть удалена.
type MoveOptions struct {
	CopyOptions
	// DeleteOld удаляет предыдущую ветку без вопроса. В интерактивном режиме
	// без этого флага решение принимает пользователь.
	DeleteOld bool
}

// copyResult описывает выполненный перенос работы в новую ветку.
// Пустой Target означает, что сценарий отменён пользователем.
type copyResult struct {
	Source      string
	Target      string
	Base        string
	BaseRef     string
	Changes     CopyChanges
	Commits     []string
	Interactive bool
}

// ParseCopyChanges разбирает значение флага --changes.
func ParseCopyChanges(s string) (CopyChanges, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "uncommitted":
		return CopyUncommitted, nil
	case "all":
		return CopyAll, nil
	default:
		return 0, fmt.Errorf("invalid --changes %q: use uncommitted or all", s)
	}
}

// Run переключает на существующую ветку либо создаёт новую, сохраняя
// незакоммиченную работу в стэш и возвращая ранее отложенную.
func Run(opts Options) error {
	opts = withDefaults(opts)
	ctx, err := repoContext()
	if err != nil {
		return err
	}
	cur, def := ctx.Current, ctx.Default

	target := strings.TrimSpace(opts.Branch)
	interactive := target == ""
	fromList := false
	if interactive {
		recent, err := recentFor(def, cur, opts.Days)
		if err != nil {
			return err
		}
		target, fromList, err = promptTarget(recent, opts.Days, opts.In)
		if err != nil {
			return err
		}
		if target == "" {
			i18n.Yellow("Cancelled.")
			return nil
		}
	}

	if err := validateBranchName(target); err != nil {
		return err
	}
	if target == cur {
		i18n.Yellow("Already on branch %s.", target)
		return nil
	}
	remote, onRemote := remoteBranchRef(target)
	// Введённое вручную имя существующей ветки — это переключение на неё,
	// о чём нужно предупредить: пользователь мог ожидать создания новой.
	if interactive && !fromList && (localBranchExists(target) || onRemote) {
		if !confirm(opts.In, true, "Branch %s already exists, switching to it? [Y/n]: ", target) {
			i18n.Yellow("Cancelled.")
			return nil
		}
	}
	if localBranchExists(target) {
		return switchExisting(cur, target)
	}
	if onRemote {
		return switchTracking(cur, target, remote)
	}

	base, err := chooseBase(opts, def, cur, interactive, true, false)
	if err != nil {
		return err
	}
	return createBranch(cur, target, base)
}

// RunCopy создаёт новую ветку и копирует в неё незакоммиченные изменения
// либо все уникальные изменения текущей ветки. Стэш исходной ветки остаётся:
// при возврате в неё отложенные изменения можно развернуть.
func RunCopy(opts CopyOptions) error {
	_, err := transferWork(opts, true)
	return err
}

// RunMove создаёт новую ветку, переносит в неё работу и предлагает удалить
// предыдущую ветку. В отличие от copy стэш после переноса удаляется.
func RunMove(opts MoveOptions) error {
	opts.Options = withDefaults(opts.Options)
	res, err := transferWork(opts.CopyOptions, false)
	if err != nil {
		return err
	}
	return offerDeleteSource(opts, res)
}

// transferWork выполняет сценарий создания ветки и переноса в неё работы.
// copyMode включает копирование: изменения сохраняются и в стэше новой ветки.
func transferWork(opts CopyOptions, copyMode bool) (copyResult, error) {
	opts.Options = withDefaults(opts.Options)
	ctx, err := repoContext()
	if err != nil {
		return copyResult{}, err
	}
	cur, def := ctx.Current, ctx.Default

	target := strings.TrimSpace(opts.Branch)
	interactive := target == ""
	if interactive {
		recent, err := recentFor(def, cur, opts.Days)
		if err != nil {
			return copyResult{}, err
		}
		printRecent(recent, opts.Days)
		target = promptLine(opts.In, "New branch name: ")
		if target == "" {
			i18n.Yellow("Cancelled.")
			return copyResult{}, nil
		}
	}

	if err := validateBranchName(target); err != nil {
		return copyResult{}, err
	}
	if localBranchExists(target) {
		return copyResult{}, fmt.Errorf("%s", i18n.T("Branch %q already exists", target))
	}
	if _, ok := remoteBranchRef(target); ok {
		return copyResult{}, fmt.Errorf("%s", i18n.T("Branch %q already exists", target))
	}

	base, err := chooseBase(opts.Options, def, cur, interactive, false, true)
	if err != nil {
		return copyResult{}, err
	}
	changes := opts.Changes
	if interactive {
		changes, err = promptChanges(opts.In)
		if err != nil {
			return copyResult{}, err
		}
	}
	baseRef, commits, err := copyToBranch(cur, target, base, changes, copyMode)
	if err != nil {
		return copyResult{}, err
	}
	return copyResult{
		Source:      cur,
		Target:      target,
		Base:        base,
		BaseRef:     baseRef,
		Changes:     changes,
		Commits:     commits,
		Interactive: interactive,
	}, nil
}

// withDefaults заполняет значения, без которых сценарий не имеет смысла.
func withDefaults(opts Options) Options {
	if opts.Days <= 0 {
		opts.Days = DefaultDays
	}
	if opts.In == nil {
		opts.In = os.Stdin
	}
	return opts
}

// gitContext — общее состояние репозитория для сценариев flow.
type gitContext struct {
	Current string
	Default string
}

// repoContext проверяет, что текущая директория — рабочий каталог git, и
// возвращает текущую и базовую ветки. Единая точка входа для сценариев,
// которым нужны эти данные до начала работы.
func repoContext() (gitContext, error) {
	if !isGitRepo() {
		return gitContext{}, fmt.Errorf("%s", i18n.T("not a git repository"))
	}
	cur, err := currentBranch()
	if err != nil {
		return gitContext{}, err
	}
	def, err := defaultBranch()
	if err != nil {
		return gitContext{}, err
	}
	return gitContext{Current: cur, Default: def}, nil
}

// recentFor возвращает недавние локальные ветки за последние days дней.
func recentFor(def, cur string, days int) ([]branch, error) {
	locals, err := listLocalBranches()
	if err != nil {
		return nil, err
	}
	return recentBranches(locals, def, cur, time.Now().AddDate(0, 0, -days), recentLimit), nil
}

// promptTarget показывает список веток и читает номер или имя.
// Пустой ввод означает отмену. Второй результат сообщает, что ветка выбрана
// из списка: тогда подтверждение переключения не требуется.
func promptTarget(recent []branch, days int, in io.Reader) (string, bool, error) {
	printRecent(recent, days)
	input := promptLine(in, "Branch name or number: ")
	if input == "" {
		return "", false, nil
	}
	if n, err := strconv.Atoi(input); err == nil {
		if n < 1 || n > len(recent) {
			return "", false, fmt.Errorf("%s", i18n.T("invalid selection"))
		}
		return recent[n-1].Name, true, nil
	}
	// Число вне диапазона int — некорректный выбор, а не имя ветки.
	if allDigits(input) {
		return "", false, fmt.Errorf("%s", i18n.T("invalid selection"))
	}
	return input, false, nil
}

// printRecent выводит недавние ветки с пометкой веток текущего пользователя.
func printRecent(recent []branch, days int) {
	if len(recent) == 0 {
		i18n.Yellow("No recent branches found.")
		return
	}
	i18n.Cyan("Recent branches (last %d days):", days)
	for i, b := range recent {
		when := humanSince(b.LastCommit)
		if b.Mine {
			when = i18n.T("mine") + ", " + when
		}
		fmt.Printf("  %d) %s  (%s)\n", i+1, b.Name, when)
	}
}

// chooseBase выбирает базовую ветку для новой ветки. Неинтерактивный режим
// использует --from либо значение по умолчанию без вопросов.
// showRelation включает показ отношения текущей ветки к базе.
func chooseBase(opts Options, def, cur string, interactive, preferDevelop, showRelation bool) (string, error) {
	if from := strings.TrimSpace(opts.From); from != "" {
		names, err := allBranchNames()
		if err != nil {
			return "", err
		}
		if !containsName(names, from) {
			return "", fmt.Errorf("%s", i18n.T("base branch %q not found", from))
		}
		return from, nil
	}
	// Обновление origin идёт до чтения списка веток: иначе и список кандидатов,
	// и отношение веток строились бы по устаревшим ссылкам. Вывод fetch
	// подавляется, чтобы служебные строки git не засоряли диалог выбора.
	if interactive {
		if _, err := gitCapture("remote", "get-url", "origin"); err == nil {
			if _, err := gitCapture("fetch", "origin"); err != nil {
				i18n.Yellow("Could not fetch origin: %v", err)
			}
		}
	}
	names, err := allBranchNames()
	if err != nil {
		return "", err
	}
	candidates := baseCandidates(names, def)
	if len(candidates) == 0 {
		return "", fmt.Errorf("%s", i18n.T("no base branch found"))
	}
	defBase := defaultBase(def, candidates, preferDevelop)
	if !interactive {
		return defBase, nil
	}

	fmt.Println()
	i18n.Printf("Select base branch:\n")
	for i, name := range candidates {
		ref := baseRefFor(name)
		label := fmt.Sprintf("  %d) %s", i+1, ref)
		conflicts := false
		if info, err := predictConflicts(ref); err == nil && info.Count > 0 {
			conflicts = true
		}
		reason := ""
		if showRelation {
			reason = relationText(cur, ref)
		}
		switch {
		case conflicts && reason != "":
			i18n.Red("%s  %s", label, i18n.T("(conflicts: %s)", reason))
		case conflicts:
			i18n.Red("%s  %s", label, i18n.T("(conflicts expected)"))
		case reason != "":
			fmt.Printf("%s  (%s)\n", label, reason)
		default:
			fmt.Println(label)
		}
	}
	input := promptLine(opts.In, "Base branch [%s]: ", defBase)
	if input == "" {
		return defBase, nil
	}
	if n, err := strconv.Atoi(input); err == nil {
		if n < 1 || n > len(candidates) {
			return "", fmt.Errorf("%s", i18n.T("invalid selection"))
		}
		return candidates[n-1], nil
	}
	if allDigits(input) {
		return "", fmt.Errorf("%s", i18n.T("invalid selection"))
	}
	if !containsName(candidates, input) {
		return "", fmt.Errorf("%s", i18n.T("base branch %q not found", input))
	}
	return input, nil
}

// promptChanges спрашивает, что переносить в новую ветку.
func promptChanges(in io.Reader) (CopyChanges, error) {
	fmt.Println()
	i18n.Printf("What to copy:\n")
	fmt.Printf("  1) %s\n", i18n.T("Uncommitted changes only"))
	fmt.Printf("  2) %s\n", i18n.T("All unique changes"))
	input := promptLine(in, "Select [1]: ")
	switch input {
	case "", "1":
		return CopyUncommitted, nil
	case "2":
		return CopyAll, nil
	default:
		return 0, fmt.Errorf("%s", i18n.T("invalid selection"))
	}
}

// promptLine печатает подсказку и читает строку ввода.
func promptLine(in io.Reader, msgid string, args ...interface{}) string {
	i18n.Printf(msgid, args...)
	line, _ := prompt.ReadLine(in)
	return strings.TrimSpace(line)
}

// allDigits сообщает, состоит ли строка только из цифр.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// confirm задаёт вопрос с ответом по умолчанию. Пустой ответ принимает
// значение def, явные y/yes и n/no переопределяют его.
func confirm(in io.Reader, def bool, msgid string, args ...interface{}) bool {
	switch strings.ToLower(promptLine(in, msgid, args...)) {
	case "y", "yes":
		return true
	case "n", "no":
		return false
	default:
		return def
	}
}

// switchExisting переключает на существующую локальную ветку.
func switchExisting(cur, target string) error {
	stash, stashed, err := pushStash(target, cur)
	if err != nil {
		return fmt.Errorf("%s: %w", i18n.T("could not stash changes"), err)
	}
	if err := gitStream("switch", target); err != nil {
		if stashed {
			restoreEntry(stash)
		}
		return fmt.Errorf("%s: %w", i18n.T("could not switch to %s", target), err)
	}
	i18n.Green("Switched to branch %s.", target)
	if stashed {
		restoreEntry(stash)
	}
	return nil
}

// switchTracking создаёт локальную ветку из удалённой и переключается на неё.
func switchTracking(cur, target, remote string) error {
	stash, stashed, err := pushStash(target, cur)
	if err != nil {
		return fmt.Errorf("%s: %w", i18n.T("could not stash changes"), err)
	}
	if err := gitStream("switch", "-c", target, "--track", remote); err != nil {
		if stashed {
			restoreEntry(stash)
		}
		return fmt.Errorf("%s: %w", i18n.T("could not switch to %s", target), err)
	}
	i18n.Green("Checked out %s tracking %s.", target, remote)
	if stashed {
		restoreEntry(stash)
	}
	return nil
}

// createBranch создаёт ветку от обновлённой базы и переносит в неё стэш.
func createBranch(cur, target, base string) error {
	baseRef, err := refreshBase(base)
	if err != nil {
		return err
	}
	stash, stashed, err := pushStash(target, cur)
	if err != nil {
		return fmt.Errorf("%s: %w", i18n.T("could not stash changes"), err)
	}
	// --no-track обязателен: иначе git повесит upstream новой ветки на базовую,
	// и обычный git push может отправить коммиты в неё.
	if err := gitStream("switch", "--no-track", "-c", target, baseRef); err != nil {
		if stashed {
			restoreEntry(stash)
		}
		return fmt.Errorf("%s: %w", i18n.T("could not create branch %s", target), err)
	}
	i18n.Green("Created branch %s from %s.", target, baseRef)
	if stashed {
		restoreEntry(stash)
	}
	return nil
}

// copyToBranch создаёт ветку от базы и копирует в неё выбранные изменения.
// Стэши создаются в исходной ветке до переключения: в режиме copy — для
// исходной и новой ветки, в режиме move — только для исходной.
func copyToBranch(cur, target, base string, changes CopyChanges, copyMode bool) (string, []string, error) {
	baseRef, err := refreshBase(base)
	if err != nil {
		return "", nil, err
	}

	// Коммиты нужны и для переноса, и для проверки безопасности удаления
	// исходной ветки в сценарии move.
	commits, err := commitsBetween(baseRef, "HEAD")
	if err != nil {
		return "", nil, err
	}

	srcStash, stashed, err := pushStash(cur, "")
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", i18n.T("could not stash changes"), err)
	}
	var tgtStash stashEntry
	if stashed && copyMode {
		// Второй стэш с тем же содержимым нужен новой ветке, поэтому
		// изменения возвращаются в дерево и снова убираются.
		if err := applyStashKeep(srcStash); err != nil {
			return "", nil, err
		}
		var stashedTgt bool
		tgtStash, stashedTgt, err = pushStash(target, "")
		if err != nil {
			return "", nil, fmt.Errorf("%s: %w", i18n.T("could not stash changes"), err)
		}
		if !stashedTgt {
			return "", nil, fmt.Errorf("stash for branch %s was not created", target)
		}
	}
	if err := gitStream("switch", "--no-track", "-c", target, baseRef); err != nil {
		if stashed {
			restoreEntry(srcStash)
		}
		return "", nil, fmt.Errorf("%s: %w", i18n.T("could not create branch %s", target), err)
	}
	i18n.Green("Created branch %s from %s.", target, baseRef)

	if changes == CopyAll {
		for _, sha := range commits {
			conflict, err := cherryPick(sha)
			if err != nil {
				if conflict || cherryPickInProgress() {
					i18n.Red("Cherry-pick stopped at %s.", shortSHA(sha))
					i18n.Yellow("Resolve conflicts, then run: git cherry-pick --continue")
					i18n.Yellow("To abort: git cherry-pick --abort")
					if stashed {
						i18n.Yellow("Uncommitted changes are safe in %s.",
							pendingStash(copyMode, srcStash, tgtStash).Ref)
					}
				}
				return baseRef, commits, err
			}
		}
		if len(commits) > 0 {
			i18n.Green("Transferred commits: %d.", len(commits))
		}
	}
	if stashed {
		if copyMode {
			if err := applyStashKeep(tgtStash); err != nil {
				i18n.Red("%v", err)
				i18n.Yellow("Your changes are safe in %s. Restore manually: git stash apply %s",
					tgtStash.Ref, tgtStash.Ref)
			}
		} else {
			restoreEntry(srcStash)
		}
	}
	return baseRef, commits, nil
}

// pendingStash возвращает стэш, который останется неприменённым при сбое:
// в режиме copy это стэш новой ветки, в режиме move — исходной.
func pendingStash(copyMode bool, src, tgt stashEntry) stashEntry {
	if copyMode {
		return tgt
	}
	return src
}

// offerDeleteSource предлагает удалить ветку, из которой перенесена работа.
// Ветка сохраняется, если она корневая или содержит неперенесённые коммиты.
func offerDeleteSource(opts MoveOptions, res copyResult) error {
	if res.Target == "" {
		return nil
	}
	def, err := defaultBranch()
	if err != nil {
		return err
	}
	if res.Source == res.Base || isRootBranch(res.Source, def) {
		return nil
	}
	if res.Changes == CopyUncommitted && len(res.Commits) > 0 {
		i18n.Yellow("Branch %s is kept: it has %d commit(s) that were not moved.",
			res.Source, len(res.Commits))
		return nil
	}
	remove := opts.DeleteOld
	if !remove && res.Interactive {
		remove = confirm(opts.In, false, "Delete previous branch %s? [y/N]: ", res.Source)
	}
	if !remove {
		i18n.Yellow("Branch %s kept.", res.Source)
		return nil
	}
	return deleteBranch(res.Source)
}

// deleteBranch удаляет локальную ветку. Ветка origin не затрагивается.
func deleteBranch(name string) error {
	if err := gitStream("branch", "-D", name); err != nil {
		return fmt.Errorf("%s: %w", i18n.T("could not delete branch %s", name), err)
	}
	i18n.Green("Deleted branch %s.", name)
	if _, ok := remoteBranchRef(name); ok {
		i18n.Yellow("Remote branch origin/%s is not deleted.", name)
	}
	return nil
}

// refreshBase возвращает ссылку для ветвления и явно сообщает, от чего
// создаётся ветка. Если ветка есть на origin, она обновляется через fetch
// и используется origin/<base>; при недоступном origin берётся локальная.
func refreshBase(base string) (string, error) {
	if remote, ok := remoteBranchRef(base); ok {
		if err := gitStream("fetch", "origin", base); err != nil {
			if !localBranchExists(base) {
				return "", err
			}
			i18n.Yellow("Could not fetch %s from origin, using local branch: %v", base, err)
			return announceBase(base), nil
		}
		return announceBase(remote), nil
	}
	if localBranchExists(base) {
		return announceBase(base), nil
	}
	return "", fmt.Errorf("%s", i18n.T("base branch %q not found", base))
}

// baseRefFor возвращает ссылку, от которой будет создана ветка.
func baseRefFor(name string) string {
	if ref, ok := remoteBranchRef(name); ok {
		return ref
	}
	return name
}

// announceBase печатает выбранную ссылку, чтобы выбор не был скрытым.
func announceBase(ref string) string {
	i18n.Cyan("Base: %s", ref)
	return ref
}

// commitsBetween возвращает коммиты head, отсутствующие в base, от старых к новым.
func commitsBetween(base, head string) ([]string, error) {
	out, err := gitCapture("rev-list", "--reverse", base+".."+head)
	if err != nil {
		return nil, err
	}
	return splitLines(out), nil
}

// cherryPick переносит один коммит. Для merge-коммитов берётся основная
// линия. Коммит, ставший пустым после переноса, пропускается.
func cherryPick(sha string) (bool, error) {
	args := []string{"cherry-pick"}
	if isMergeCommit(sha) {
		args = append(args, "-m", "1")
	}
	args = append(args, sha)

	err := gitStream(args...)
	if err == nil {
		return false, nil
	}
	if hasConflicts() {
		return true, err
	}
	// Пустой коммит: git оставил операцию незавершённой, пропускаем её.
	if skipErr := gitStream("cherry-pick", "--skip"); skipErr != nil {
		return false, fmt.Errorf("%w: %s", err,
			i18n.T("cherry-pick state is unclear; run git cherry-pick --abort or --continue"))
	}
	return false, nil
}

// cherryPickInProgress сообщает, осталась ли незавершённая операция cherry-pick.
func cherryPickInProgress() bool {
	_, err := gitCapture("rev-parse", "--verify", "--quiet", "CHERRY_PICK_HEAD")
	return err == nil
}

// isMergeCommit сообщает, имеет ли коммит более одного родителя.
func isMergeCommit(sha string) bool {
	out, err := gitCapture("rev-list", "--parents", "-n", "1", sha)
	if err != nil {
		return false
	}
	return len(strings.Fields(out)) > 2
}

// hasConflicts сообщает, остались ли неразрешённые конфликты индекса.
func hasConflicts() bool {
	out, err := gitCapture("ls-files", "--unmerged")
	return err == nil && out != ""
}

// shortSHA сокращает хэш коммита для вывода.
func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
