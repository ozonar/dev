package search

import (
	"encoding/json"
	"fmt"

	"dev/internal/ai"
	"dev/internal/i18n"
)

// maxIterations — предел шагов агентного цикла. Защищает от зацикливания
// модели на вызовах инструментов: каждый шаг либо запрашивает инструменты,
// либо завершает работу финальным ответом.
const maxIterations = 12

// Model — часть AI-клиента, нужная агенту. Интерфейс позволяет тестировать
// цикл с предсказуемой моделью без обращений к сети; его реализует *ai.Client.
type Model interface {
	ChatTools(history []ai.HistoryEntry, tools []ai.ToolSpec, temperature float64) (ai.ChatResult, error)
}

// Agent ищет в проекте места, релевантные задаче, ведя диалог с моделью,
// который прерывается вызовами инструментов glob/grep/read.
type Agent struct {
	root  string
	model Model
	tools *tools
}

// NewAgent создаёт агент поиска для корня проекта root с заданной моделью.
func NewAgent(root string, m Model) *Agent {
	return &Agent{root: root, model: m, tools: &tools{root: root}}
}

// systemPrompt задаёт поведение модели: исследовать кодовую базу
// инструментами и вернуть финальный JSON со списком находок.
const systemPrompt = `You are a code-search agent. The user gives you a development task. Your job is to find the places in the codebase that will be useful for that task.

You have three tools: glob (find files by pattern), grep (search file contents by regex), read (read a file or a line range). Work iteratively: call tools to explore the code, inspect candidates, and only then answer.

When you are confident, stop calling tools and reply with ONLY a JSON object in this exact format:
{
  "findings": [
    {
      "path": "relative/path/to/file.go",
      "start_line": 10,
      "end_line": 42,
      "symbol": "optional function or type name",
      "why": "why this place matters for the task"
    }
  ]
}

Rules:
- Only include places that really exist in the codebase; use paths you saw in tool results.
- Prefer a few precise findings over many vague ones.
- start_line and end_line must be the exact lines of the relevant code (the snippet is read from the file by these numbers).
- Do not invent files, symbols or line numbers.
- The final message must contain only the JSON object, without explanations or markdown.`

// Run выполняет поиск по задаче task и возвращает обогащённые находки.
// Цикл прерывается, когда модель отвечает финальным JSON без вызовов
// инструментов, либо по достижении maxIterations.
func (a *Agent) Run(task string) ([]Finding, error) {
	history := []ai.HistoryEntry{
		{Role: "system", Content: systemPrompt},
		{Role: "system", Content: i18n.T("Answer in English ONLY")},
		{Role: "user", Content: task},
	}

	specs := a.tools.Specs()
	for i := 0; i < maxIterations; i++ {
		res, err := a.model.ChatTools(history, specs, 0.1)
		if err != nil {
			return nil, err
		}

		// Финальный ответ без вызовов инструментов — разбираем находки.
		if len(res.ToolCalls) == 0 {
			return parseFindings(a.root, res.Content)
		}

		// Фиксируем запрошенные вызовы и добавляем результаты инструментов.
		history = append(history, ai.HistoryEntry{
			Role:      "assistant",
			Content:   res.Content,
			ToolCalls: res.ToolCalls,
		})
		for _, tc := range res.ToolCalls {
			output, err := a.tools.Run(tc.Name, json.RawMessage(tc.Arguments))
			if err != nil {
				output = err.Error()
			}
			history = append(history, ai.HistoryEntry{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Name,
				Content:    output,
			})
		}
	}

	return nil, fmt.Errorf("search did not finish within %d steps", maxIterations)
}
