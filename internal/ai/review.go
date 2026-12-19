package ai

import (
	"fmt"
	"regexp"
	"strings"

	"dev/internal/i18n"

	"github.com/fatih/color"
)

// Verdict — итог AI-ревью по критическим проблемам.
type Verdict int

const (
	// VerdictUnknown — модель не сообщила вердикт в ожидаемом формате.
	VerdictUnknown Verdict = iota
	// VerdictOK — критических проблем не обнаружено.
	VerdictOK
	// VerdictCritical — обнаружены критические проблемы.
	VerdictCritical
)

// verdictRe ищет строку вердикта в ответе модели. Маркер запрашивается
// промптом на английском и не зависит от языка текста ревью.
var verdictRe = regexp.MustCompile(`(?mi)^\s*VERDICT\s*:\s*(CRITICAL|OK)\s*$`)

// parseVerdict извлекает вердикт из ответа модели. Если маркер встречается
// несколько раз, решающей считается последняя строка: промпт требует
// вердикт в самом конце ответа.
func parseVerdict(review string) Verdict {
	matches := verdictRe.FindAllStringSubmatch(review, -1)
	if len(matches) == 0 {
		return VerdictUnknown
	}
	if strings.EqualFold(matches[len(matches)-1][1], "CRITICAL") {
		return VerdictCritical
	}
	return VerdictOK
}

// printVerdict выводит итог ревью по критическим проблемам в stderr:
// stdout зарезервирован под сам текст ревью.
func printVerdict(v Verdict) {
	switch v {
	case VerdictCritical:
		i18n.RedErr("AI review verdict: CRITICAL")
	case VerdictOK:
		i18n.GreenErr("AI review verdict: OK")
	default:
		i18n.YellowErr("AI review verdict: unknown (the model did not report a verdict)")
	}
}

// verdictPrompt — системный промпт для повторного запроса вердикта
// по готовому ревью; сам код при этом не отправляется.
const verdictPrompt = `Тебе передан готовый текст код-ревью. Не переписывай и не дополняй его.
Определи вердикт по правилам:
- VERDICT: CRITICAL — если в ревью есть хотя бы одна критическая проблема: runtime-баг, утечка ресурсов, уязвимость, потеря данных, неверная бизнес-логика;
- VERDICT: OK — если критических проблем нет.

Ответь ровно одной строкой без пояснений:
VERDICT: CRITICAL
или
VERDICT: OK`

// buildReviewPrompt формирует системный промпт для код-ревью.
// Просит LLM не выдумывать проблем, которых нет, и фокусироваться
// на реально критических местах.
func buildReviewPrompt(text string) string {
	return fmt.Sprintf(`Ты — опытный senior-ревьюер кода. Ты ТОЛЬКО анализируешь предоставленный код. Ты ничего не исправлял и не менял.
Проанализируй код и честно перечисли РЕАЛЬНЫЕ проблемы, которые видишь в нём.

САМОЕ ВАЖНОЕ ПРАВИЛО — БУДЬ ЧЕСТНЫМ:
- Никогда не утверждай, что что-то «исправлено», «улучшено», «добавлено» или «выполнено», ЕСЛИ ты этого не видишь в коде. Ты не автор изменений и ничего не правил.
- Если видишь ошибку, опечатку или баг — честно укажи её
- Категорически НЕ выдумывай проблем, которых нет. Не приписывай коду несуществующие свойства.
- Если код корректен и проблем нет — так и напиши, не сочиняя их.

КОНТЕКСТ НЕПОЛНЫЙ: передан diff или фрагменты, а не весь проект.
- Отсутствие определения символа в тексте НЕ значит, что он не определён.
- Не сообщай об «undefined», если это следует только из отсутствия кода.
- В diff видны только изменённые строки. Отсутствие импорта, функции, поля или типа в diff НЕ является ошибкой компиляции.
- ЗАПРЕЩЕНО сообщать о missing import, undefined symbol, «код не соберётся» или «не компилируется», если это нельзя подтвердить по предоставленному тексту. Сборка проверяется отдельно и не входит в эту задачу.

Формат ответа (простым текстом, без JSON):
1. **Критические проблемы** — только то, что реально ломает работу: runtime-баг, утечка ресурсов, уязвимость, потеря данных, неверная бизнес-логика. Если раздел пуст — напиши 'не обнаружено'.
2. **Потенциальные проблемы** — замечания, которые не ломают работу сейчас: инфраструктура и процессы разработки, а также всё, что может сломаться при определённых условиях или в будущем.
3. **Стиль и поддерживаемость** — замечания о читаемости и поддержке кода, которые не влияют на его работу.
4. **Признаки нейрослопа** — места, подозрительные с точки зрения интерфейса и логики: два разных подхода для одних и тех же действий, показ пользователю того, что ему не нужно или не обязательно видеть, странная логика там, где можно очевидно проще, лишние сущности, обёртки и абстракции без пользы. Если таких мест нет — напиши 'не обнаружено'.

Правила:
- Опирайся ТОЛЬКО на предоставленный код. Не придумывай контекст.
- Для каждой проблемы укажи файл (если известен) и краткое описание.
- Отделяй действительно критичное от косметики.
- Критичность определяется поломкой работы: runtime, безопасность, данные, бизнес-логика. Всё остальное относится к разделам 2, 3 или 4.

Обязательное завершение ответа — отдельная последняя строка с вердиктом:
VERDICT: CRITICAL — если обнаружена хотя бы одна критическая проблема;
VERDICT: OK — если критических проблем нет.

=== Код для ревью ===
%s`, text)
}

// minReviewRunes — минимальная длина ответа ревью в символах.
// Более короткий ответ считается отпиской модели, а не ревью.
const minReviewRunes = 10

// queryReviewText отправляет текстовый запрос к LLM через общий клиент
// и возвращает ответ текстом. В отличие от queryLLM (который ждёт
// JSON-объект с командами), здесь принимается произвольный текстовый ответ.
// Авторетрай на временные ошибки выполняет клиент.
func queryReviewText(cfg *Config, history []HistoryEntry) (string, error) {
	history = prepareHistoryForSend(history)
	return NewClient(cfg).ChatMinLength(history, 0.2, minReviewRunes)
}

// renderMarkdown применяет базовое markdown-форматирование к строке:
// **жирный** текст и `инлайн-код`.
func renderMarkdown(md string) string {
	bold := color.New(color.Bold).SprintFunc()
	code := color.New(color.FgCyan).SprintFunc()

	// Сначала инлайн-код, затем жирный.
	withCode := replaceInline(md, "`", func(s string) string { return code(s) })
	return replaceInline(withCode, "**", func(s string) string { return bold(s) })
}

// replaceInline оборачивает текст между парными маркерами marker в wrap.
// Если пара не закрыта — оставляет текст как есть.
func replaceInline(s, marker string, wrap func(string) string) string {
	var sb strings.Builder
	rest := s
	for {
		open := strings.Index(rest, marker)
		if open < 0 {
			sb.WriteString(rest)
			break
		}
		close := strings.Index(rest[open+len(marker):], marker)
		if close < 0 {
			sb.WriteString(rest)
			break
		}
		close += open + len(marker)

		sb.WriteString(rest[:open])
		sb.WriteString(wrap(rest[open+len(marker) : close]))
		rest = rest[close+len(marker):]
	}
	return sb.String()
}

// RunCodeReview выполняет AI-код-ревью переданного кода и возвращает вердикт.
// text — строка с изменениями (diff) либо полным содержимым изменённых файлов.
func RunCodeReview(text, instruction string) (Verdict, error) {
	cfg, err := LoadConfig()
	if err != nil {
		i18n.RedErr("Config error: %v", err)
		if err := InteractiveEditConfig(); err != nil {
			return VerdictUnknown, err
		}
		cfg, err = LoadConfig()
		if err != nil {
			return VerdictUnknown, fmt.Errorf(i18n.T("config still invalid after edit: %w"), err)
		}
	}

	history := []HistoryEntry{
		{Role: "system", Content: buildReviewPrompt(text)},
		{Role: "system", Content: i18n.T("Answer in English ONLY")},
		{Role: "system", Content: i18n.T("Review the provided code.")},
	}

	if instr := strings.TrimSpace(instruction); instr != "" {
		history = append(history, HistoryEntry{Role: "user", Content: instr})
	}

	i18n.CyanErr("Sending code to LLM for review...")
	review, err := queryReviewText(cfg, history)
	if err != nil {
		return VerdictUnknown, err
	}

	verdict := parseVerdict(review)
	if verdict == VerdictUnknown {
		var answer string
		verdict, answer = requestVerdict(cfg, review)
		if answer != "" {
			review = strings.TrimRight(review, "\n") + "\n\n" + answer
		}
	}

	i18n.GreenErr("=== AI Code Review ===")
	fmt.Println(renderMarkdown(review))
	printVerdict(verdict)
	return verdict, nil
}

// requestVerdict просит модель вынести вердикт по готовому ревью, не отправляя
// код повторно. Возвращает разобранный вердикт и текст ответа модели;
// при ошибке запроса вердикт — VerdictUnknown, ответ — пустая строка.
func requestVerdict(cfg *Config, review string) (Verdict, string) {
	history := []HistoryEntry{
		{Role: "system", Content: verdictPrompt},
		{Role: "user", Content: review},
	}
	answer, err := NewClient(cfg).ChatMinLength(history, 0, minReviewRunes)
	if err != nil {
		return VerdictUnknown, ""
	}
	return parseVerdict(answer), answer
}
