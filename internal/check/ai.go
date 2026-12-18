package check

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dev/internal/ai"
	"dev/internal/detector"
	"dev/internal/i18n"
)

// Ошибки, означающие, что AI-ревью не пройдено.
var (
	// ErrCriticalFindings — модель обнаружила критические проблемы.
	ErrCriticalFindings = errors.New("AI review found critical issues")
	// ErrVerdictUnknown — модель не сообщила вердикт, поэтому гарантировать
	// отсутствие критических проблем нельзя.
	ErrVerdictUnknown = errors.New("AI review did not report a verdict")
)

// RunAI выполняет AI-код-ревью изменённого кода.
// info — уже определённая информация о проекте (детекция и принудительный
// язык из флагов выполняются на уровне команд перед вызовом).
// Возвращает ErrCriticalFindings или ErrVerdictUnknown, если ревью не пройдено.
func RunAI(info *detector.ProjectInfo, opts Options, instruction string) error {
	budget := reviewBudget(opts.Budget)

	i18n.GreenErr("Project: %s (%s)", info.Language, info.Framework)

	// Определяем объём проверки.
	scope, err := resolveScopeForAI(opts, budget)
	if err != nil {
		return err
	}

	// Формируем текст для отправки на ревью в зависимости от объёма.
	text := scope.GetChanges()

	// Если отправить нечего — выходим.
	if text == "" {
		i18n.YellowErr("Nothing to send. Aborting review.")
		return nil
	}

	if opts.Expand {
		// Базовый текст изменений сохраняется, а остаток бюджета заполняется
		// целыми функциями вокруг изменённых строк.
		originalSize := len([]rune(text))
		res := expandChangesToFunctions(text, budget)
		text = res.text
		switch {
		case res.addedFunctions > 0 && res.addedFunctions == res.totalFunctions:
			i18n.CyanErr("Context expanded: all changes extended to whole functions.")
		case res.addedFunctions > 0:
			i18n.YellowErr("Context expanded: some changes extended to whole functions (due to budget: needs %s, budget %s)",
				formatSize(res.neededBudget), formatSize(budget))
		case res.truncated:
			i18n.YellowErr("Context reduced: code detail reduced and part of the code was left out of the review (due to budget: needs %s, reduced to %s, budget %s)",
				formatSize(originalSize), formatSize(res.shrunkSize), formatSize(budget))
		case res.reduced:
			i18n.YellowErr("Context reduced: code detail reduced (due to budget: needs %s, budget %s)",
				formatSize(originalSize), formatSize(budget))
		}
	} else if len([]rune(text)) > budget {
		// Ограничиваем размер отправляемого кода заданным бюджетом символов.
		// Обрезаем по рунам, чтобы не разорвать многобайтовый символ UTF-8.
		i18n.YellowErr("Code exceeds %d characters, truncating.", budget)
		text = ai.ClampToChars(text, budget)
	}

	verdict, err := ai.RunCodeReview(text, instruction)
	if err != nil {
		return err
	}

	switch verdict {
	case ai.VerdictOK:
		return nil
	case ai.VerdictCritical:
		return ErrCriticalFindings
	default:
		return ErrVerdictUnknown
	}
}

// reviewBudget возвращает бюджет символов текста кода для AI-ревью.
// Если бюджет не указан, берётся значение по умолчанию ai.MaxReviewTotalChars.
func reviewBudget(budget int) int {
	if budget <= 0 {
		return ai.MaxReviewTotalChars
	}
	return budget
}

// resolveScopeForAI определяет объём для AI-ревью: явный Scope из флагов,
// интерактивный выбор без варианта "весь код", либо default.
func resolveScopeForAI(opts Options, budget int) (Scope, error) {
	if opts.Scope != nil {
		return *opts.Scope, nil
	}
	if opts.Interactive {
		return promptScopeForAI(opts.Expand, budget)
	}
	// Без интерактивности берём default (изменённый код или всё, если нет git).
	return ScopeDefault(), nil
}

// readScopeFiles читает содержимое файлов из списка и объединяет его в текст.
// Пропускает бинарные файлы и файлы, размер которых превышает общий лимит
// MaxReviewFileSize: такие файлы (например, изображения) в ревью не попадают.
// Размер проверяется через os.Stat до чтения, чтобы не загружать в память
// потенциально огромные файлы.
func readScopeFiles(files []string) string {
	var sb strings.Builder

	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			// Файл мог быть удалён или это директория — пропускаем.
			continue
		}
		if info.Size() > ai.MaxReviewFileSize {
			// Слишком большой файл исключаем ещё до чтения.
			continue
		}

		data, err := os.ReadFile(f)
		if err != nil {
			// Файл мог быть удалён между stat и чтением — пропускаем.
			continue
		}
		if strings.ContainsRune(string(data), 0) {
			// Признак бинарного файла — пропускаем.
			continue
		}

		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		fmt.Fprintf(&sb, "===== %s =====\n", filepath.ToSlash(f))
		sb.Write(data)
	}

	return sb.String()
}
