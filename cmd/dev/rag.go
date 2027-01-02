package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"dev/internal/ai"
	"dev/internal/embed"
	"dev/internal/i18n"
	"dev/internal/prompt"
	"dev/internal/rag"

	"github.com/spf13/cobra"
)

var (
	// ragRaw — вывод только результатов поиска, без LLM-ответа (для агентов).
	ragRaw bool
	// ragTop — сколько фрагментов возвращать.
	ragTop int
	// ragPath — цель индексации: файл или каталог. Пусто — текущий каталог.
	ragPath string
)

var ragCmd = &cobra.Command{
	Use:   "rag [question]",
	Short: "Semantic search and Q&A over a project index or a single document",
	Long: `Build and query a semantic index of the project code or of a single document.

Without arguments it shows the index status and a maintenance menu
(index, update, clear). With a question it ensures the index is up to date,
retrieves the most relevant fragments and answers with an LLM.

The target is the current directory by default; --path selects a file (a single
document such as PDF, DOCX or HTML) or a directory (the whole project).

Flags:
  --path P  file or directory to index and query (default: current directory)
  --raw     print raw retrieval results without an LLM answer (for agents)
  --top N   number of fragments to retrieve (default 5)

Embeddings are configured via EMBED_ENDPOINT, EMBED_TOKEN and EMBED_MODEL
in the dev config (see 'dev self-config').`,
	Args: cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runRag(args)
	},
}

func init() {
	ragCmd.Flags().BoolVar(&ragRaw, "raw", false, "Print raw retrieval results without LLM answer")
	ragCmd.Flags().IntVar(&ragTop, "top", 5, "Number of fragments to retrieve")
	ragCmd.Flags().StringVar(&ragPath, "path", "", "Path to a file or directory to index and query (default: current directory)")
}

// runRag — точка входа команды dev rag.
func runRag(args []string) {
	target, err := ragTarget()
	if err != nil {
		i18n.Red("Failed to determine the target path: %v", err)
		return
	}
	if len(args) == 0 {
		ragMenu(target)
		return
	}
	ragAsk(target, strings.Join(args, " "), ragRaw)
}

// ragTarget возвращает цель индексации: путь из --path или текущий каталог.
func ragTarget() (string, error) {
	if ragPath != "" {
		return ragPath, nil
	}
	return os.Getwd()
}

// isFileTarget сообщает, что цель — отдельный файл (а не каталог). Для файла
// результаты выводятся как текст, без номеров строк.
func isFileTarget(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ragMenu показывает статус индекса и меню обслуживания.
func ragMenu(target string) {
	st, err := rag.GetStatus(target)
	if err != nil {
		i18n.Red("Failed to read index status: %v", err)
		return
	}

	fmt.Println()
	i18n.Cyan("=== RAG index ===")
	fmt.Println(i18n.T("Target: %s", st.Root))
	if !st.Exists {
		i18n.Yellow("Index not found.")
	} else {
		fmt.Println(i18n.T("Model: %s", st.Model))
		fmt.Println(i18n.T("Files: %d", st.Files))
		fmt.Println(i18n.T("Chunks: %d", st.Chunks))
		if st.IndexedAt > 0 {
			fmt.Println(i18n.T("Indexed at: %s", time.Unix(st.IndexedAt, 0).Format(time.RFC3339)))
		}
	}

	// Без интерактивного ввода (например, вызов из агента) меню не показываем:
	// иначе неожиданно запустилась бы индексация.
	if !stdinIsTerminal() {
		return
	}

	fmt.Println()
	// Без индекса осмысленно только построение — оно и является дефолтом.
	if !st.Exists {
		fmt.Println(i18n.T("1. Index"))
		prompt.Line(os.Stdin, os.Stdout, i18n.T("Select action [1]: "))
		ragRunIndex(target)
		return
	}

	fmt.Println(i18n.T("1. Update"))
	fmt.Println(i18n.T("2. Reindex from scratch"))
	fmt.Println(i18n.T("3. Clear"))
	input := prompt.Line(os.Stdin, os.Stdout, i18n.T("Select action [1]: "))
	switch strings.TrimSpace(input) {
	case "2":
		ragRunIndex(target)
	case "3":
		ragRunClear(target)
	default:
		ragRunUpdate(target)
	}
}

// ragRunIndex выполняет полную переиндексацию цели.
func ragRunIndex(target string) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}
	i18n.Cyan("Indexing %s ...", target)
	start := time.Now()
	stats, err := rag.Index(target, client.Model, client)
	if err != nil {
		i18n.Red("Indexing failed: %v", err)
		return
	}
	i18n.Green("Indexed %d files (%d chunks, %d skipped) in %s",
		stats.Indexed, stats.Chunks, stats.Skipped, time.Since(start).Round(time.Millisecond))
}

// ragRunUpdate выполняет инкрементальное обновление индекса.
func ragRunUpdate(target string) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}
	i18n.Cyan("Updating index for %s ...", target)
	stats, err := rag.Update(target, client.Model, client)
	if err != nil {
		i18n.Red("Index update failed: %v", err)
		return
	}
	i18n.Green("Updated: %d indexed, %d removed, %d skipped.",
		stats.Indexed, stats.Removed, stats.Skipped)
}

// ragRunClear удаляет индекс цели.
func ragRunClear(target string) {
	if !prompt.Confirm(os.Stdin, os.Stdout, i18n.T("Delete the index for this target? [y/N]: "), false) {
		i18n.Yellow("Cancelled.")
		return
	}
	if err := rag.Clear(target); err != nil {
		i18n.Red("Failed to clear index: %v", err)
		return
	}
	i18n.Green("Index cleared.")
}

// ragAsk обновляет индекс (при необходимости), выполняет поиск и отвечает.
// При raw=true LLM не вызывается: выводятся только найденные фрагменты.
func ragAsk(target, query string, raw bool) {
	client, err := ragEmbedder()
	if err != nil {
		i18n.Red("%v", err)
		return
	}

	st, err := rag.GetStatus(target)
	if err != nil {
		i18n.Red("Failed to read index status: %v", err)
		return
	}
	if !st.Exists {
		i18n.Yellow("Building the index for the first time...")
	}
	stats, err := rag.Update(target, client.Model, client)
	if err != nil {
		i18n.Red("Index update failed: %v", err)
		return
	}
	if stats.Indexed > 0 || stats.Removed > 0 {
		i18n.Cyan("Index updated: %d indexed, %d removed.", stats.Indexed, stats.Removed)
	}

	qvec, err := client.Embed(query)
	if err != nil {
		i18n.Red("Failed to embed the query: %v", err)
		return
	}
	results, err := rag.Search(target, client.Model, qvec, ragTop)
	if err != nil {
		i18n.Red("Search failed: %v", err)
		return
	}
	if len(results) == 0 {
		i18n.Yellow("No relevant fragments found in the index.")
		return
	}

	plain := isFileTarget(target)
	if raw {
		printRawResults(results, plain)
		return
	}

	answer, err := ragLLMAnswer(query, results, plain)
	if err != nil {
		i18n.Red("LLM answer failed: %v", err)
		return
	}
	fmt.Println()
	fmt.Println(answer)
}

// printRawResults печатает найденные фрагменты в человекочитаемом виде. Для
// отдельного файла (plain) номера строк не показываются: у документа нет
// исходной разметки строк.
func printRawResults(results []rag.Result, plain bool) {
	for _, r := range results {
		fmt.Println()
		if plain {
			i18n.Cyan("%s (score %.3f)", r.Path, r.Score)
		} else {
			i18n.Cyan("%s:%d-%d (score %.3f)", r.Path, r.StartLine, r.EndLine, r.Score)
		}
		fmt.Println(r.Content)
	}
}

// ragSystemPrompt задаёт поведение модели при ответе по найденным фрагментам.
// Язык ответа задаётся отдельным сообщением (i18n.T("Answer in English ONLY")),
// чтобы следовать языку интерфейса, как в dev ai и dev review.
const ragSystemPrompt = "You are an assistant answering questions about the provided files. " +
	"Answer using ONLY the provided fragments. Cite sources by file name; for code also cite the line range. " +
	"If the fragments do not contain the answer, say you could not find it."

// ragLLMAnswer формирует промпт из найденных фрагментов и получает ответ LLM.
func ragLLMAnswer(query string, results []rag.Result, plain bool) (string, error) {
	cfg, err := ai.LoadConfig()
	if err != nil {
		return "", err
	}
	client := ai.NewClient(cfg)

	var b strings.Builder
	fmt.Fprintf(&b, "Question: %s\n\nFragments:\n", query)
	for _, r := range results {
		if plain {
			fmt.Fprintf(&b, "\n--- %s ---\n%s\n", r.Path, r.Content)
		} else {
			fmt.Fprintf(&b, "\n--- %s (lines %d-%d) ---\n%s\n", r.Path, r.StartLine, r.EndLine, r.Content)
		}
	}

	history := []ai.HistoryEntry{
		{Role: "system", Content: ragSystemPrompt},
		{Role: "system", Content: i18n.T("Answer in English ONLY")},
		{Role: "user", Content: b.String()},
	}
	return client.Chat(history, 0.2)
}

// stdinIsTerminal сообщает, что стандартный ввод — терминал, то есть
// пользователь может ответить на интерактивное меню.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// ragEmbedder создаёт клиента эмбеддингов из конфига.
func ragEmbedder() (*embed.Client, error) {
	cfg, err := embed.LoadConfig()
	if err != nil {
		return nil, err
	}
	return embed.NewClient(cfg), nil
}
