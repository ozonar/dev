# Дизайн: команда `dev search <задание>`

## Цель
Инструмент находит в кодовой базе места, которые пригодятся в задаче, и
возвращает их программному агенту. Работает через три примитива: `glob`,
`grep`, `read`.

## Пайплайн
```mermaid
flowchart LR
  A[Task] --> B[dev search]
  B --> C[LLM loop]
  C -->|tool call| D[glob / grep / read]
  D -->|tool result| C
  C -->|final answer| E[Findings JSON]
  E --> A
```

## Формат вывода
Набор findings, самодостаточных для агента:
- `path` — путь относительно корня
- `start_line`, `end_line`
- `symbol` — имя функции/класса, если определено
- `snippet` — фрагмент кода (окно строк, а не весь файл)
- `why` — зачем это нужно для задачи (заполняет LLM)

Основной формат — JSON (агент парсит поля). Флаг `--md` — человекочитаемый
markdown для отладки.

## Компоненты
- [`internal/ai/client.go`](internal/ai/client.go:15) — поддержка tool calling:
  `tools` в запросе, `tool_calls` в ответе, роль `tool` в истории.
  Новый метод `ChatTools(history, tools, temperature)`.
- `internal/search/tools.go` — примитивы `glob`, `grep`, `read` поверх
  [`common.WalkWithExclusions()`](internal/common/common.go:54).
- `internal/search/agent.go` — агентный цикл: запрос к LLM с описанием
  инструментов, выполнение tool calls, повтор до финального ответа.
- `internal/search/findings.go` — модель `Finding` и сериализация (JSON/markdown).
- `cmd/dev/search.go` — команда `dev search`, флаги, вывод.
- `internal/i18n/locales/ru.json` — строки интерфейса команды.

## Ограничения и правила
- Только чтение (read-only), никаких изменений в кодовой базе.
- Обход проекта исключает мусорные каталоги через `SkipDirs`; файлы `.env*`
  и файлы внутри служебных каталогов недоступны для `read`/`grep`.
- Лимит итераций агентного цикла, чтобы не зациклиться.
- Пути находок и чтения ограничены корнем проекта (`resolveInsideRoot`).
