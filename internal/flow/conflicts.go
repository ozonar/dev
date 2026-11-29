package flow

import (
	"strings"
)

// conflictInfo описывает предсказанные конфликты при переносе изменений.
type conflictInfo struct {
	Files []string
	Count int
}

// predictConflicts проверяет, даст ли перенос незакоммиченных изменений
// конфликты при ветвлении от baseRef. Рабочее дерево не изменяется:
// git stash create даёт временный снимок текущего состояния для merge-tree.
func predictConflicts(baseRef string) (conflictInfo, error) {
	dirty, err := worktreeDirty()
	if err != nil {
		return conflictInfo{}, err
	}
	var info conflictInfo
	if dirty {
		sha, err := gitCapture("stash", "create")
		if err != nil {
			return conflictInfo{}, err
		}
		if sha != "" {
			out, err := gitCaptureAllowExit1("merge-tree", "--write-tree", baseRef, sha)
			if err != nil {
				return conflictInfo{}, err
			}
			info = parseMergeTreeConflicts(out)
		}
	}
	untracked, err := untrackedConflicts(baseRef)
	if err != nil {
		return conflictInfo{}, err
	}
	info.Files = append(info.Files, untracked...)
	info.Count += len(untracked)
	return info, nil
}

// untrackedConflicts возвращает untracked-файлы, которые уже есть в базовой
// ветке: их добавление даст конфликт add/add.
func untrackedConflicts(baseRef string) ([]string, error) {
	out, err := gitCapture("ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range splitLines(out) {
		if _, err := gitCapture("cat-file", "-e", baseRef+":"+f); err == nil {
			files = append(files, f)
		}
	}
	return files, nil
}

// parseMergeTreeConflicts извлекает имена файлов из вывода git merge-tree.
func parseMergeTreeConflicts(out string) conflictInfo {
	var info conflictInfo
	for _, line := range splitLines(out) {
		if !strings.HasPrefix(line, "CONFLICT ") {
			continue
		}
		info.Count++
		if i := strings.Index(line, "Merge conflict in "); i >= 0 {
			info.Files = append(info.Files, strings.TrimSpace(line[i+len("Merge conflict in "):]))
			continue
		}
		if i := strings.Index(line, "): "); i >= 0 {
			rest := line[i+3:]
			if j := strings.Index(rest, " deleted in "); j > 0 {
				info.Files = append(info.Files, rest[:j])
			}
		}
	}
	return info
}
