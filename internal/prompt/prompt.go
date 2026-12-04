// Пакет prompt предоставляет единые хелперы интерактивного ввода:
// чтение строки, выбор номера из списка и подтверждение. Все места CLI,
// которым нужен ввод пользователя, используют этот пакет, чтобы не
// дублировать чтение и разбор ответа.
package prompt

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrInvalidSelection возвращается, когда введённый номер не входит в
// допустимый диапазон списка.
var ErrInvalidSelection = errors.New("invalid selection")

// ReadLine читает одну строку из in посимвольно, не буферизуя последующий
// ввод: после возврата в in не остаётся прочитанных, но не использованных
// байтов. ok=false, если ввод закончился, не дав ни одного байта.
func ReadLine(in io.Reader) (string, bool) {
	var b strings.Builder
	buf := make([]byte, 1)
	got := false
	for {
		n, err := in.Read(buf)
		if n > 0 {
			got = true
			if buf[0] == '\n' {
				break
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			break
		}
	}
	return b.String(), got
}

// Line выводит приглашение prompt в out и возвращает введённую строку без
// завершающих пробельных символов.
func Line(in io.Reader, out io.Writer, prompt string) string {
	_, _ = fmt.Fprint(out, prompt)
	line, _ := ReadLine(in)
	return strings.TrimSpace(line)
}

// Select выводит приглашение prompt в out и читает номер в диапазоне
// [1..count]. Пустой ввод означает выбор первого элемента (возвращает 1).
// Пустой список и некорректный номер дают ошибку.
func Select(in io.Reader, out io.Writer, prompt string, count int) (int, error) {
	if count <= 0 {
		return 0, fmt.Errorf("nothing to select")
	}
	line := Line(in, out, prompt)
	if line == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > count {
		return 0, ErrInvalidSelection
	}
	return n, nil
}

// Confirm выводит приглашение prompt в out и читает ответ да/нет. Пустой
// ответ принимает значение def; явные y/yes и n/no переопределяют его.
func Confirm(in io.Reader, out io.Writer, prompt string, def bool) bool {
	switch strings.ToLower(Line(in, out, prompt)) {
	case "y", "yes":
		return true
	case "n", "no":
		return false
	default:
		return def
	}
}
