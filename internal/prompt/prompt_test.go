package prompt

import (
	"bytes"
	"strings"
	"testing"
)

// TestReadLineStripsNewline проверяет, что перевод строки не попадает в результат.
func TestReadLineStripsNewline(t *testing.T) {
	line, ok := ReadLine(strings.NewReader("hello\nworld\n"))
	if !ok || line != "hello" {
		t.Fatalf("ReadLine = %q, %v; want %q, true", line, ok, "hello")
	}
}

// TestReadLineWithoutNewline проверяет чтение строки без завершающего перевода.
func TestReadLineWithoutNewline(t *testing.T) {
	line, ok := ReadLine(strings.NewReader("tail"))
	if !ok || line != "tail" {
		t.Fatalf("ReadLine = %q, %v; want %q, true", line, ok, "tail")
	}
}

// TestReadLineEmptyInput проверяет, что пустой ввод не даёт ни одного байта.
func TestReadLineEmptyInput(t *testing.T) {
	if _, ok := ReadLine(strings.NewReader("")); ok {
		t.Fatal("ReadLine вернула ok=true для пустого ввода")
	}
}

// TestLineTrims проверяет обрезку пробелов и вывод приглашения.
func TestLineTrims(t *testing.T) {
	var out bytes.Buffer
	got := Line(strings.NewReader("  value  \n"), &out, "prompt: ")
	if got != "value" {
		t.Fatalf("Line = %q, want %q", got, "value")
	}
	if out.String() != "prompt: " {
		t.Fatalf("вывод приглашения = %q, want %q", out.String(), "prompt: ")
	}
}

// TestSelectDefault проверяет выбор первого элемента при пустом вводе.
func TestSelectDefault(t *testing.T) {
	n, err := Select(strings.NewReader("\n"), &bytes.Buffer{}, "Select: ", 3)
	if err != nil || n != 1 {
		t.Fatalf("Select = %d, %v; want 1, nil", n, err)
	}
}

// TestSelectExplicit проверяет явный выбор номера.
func TestSelectExplicit(t *testing.T) {
	n, err := Select(strings.NewReader("3\n"), &bytes.Buffer{}, "Select: ", 3)
	if err != nil || n != 3 {
		t.Fatalf("Select = %d, %v; want 3, nil", n, err)
	}
}

// TestSelectInvalid проверяет ошибки при некорректном вводе.
func TestSelectInvalid(t *testing.T) {
	if _, err := Select(strings.NewReader("7\n"), &bytes.Buffer{}, "Select: ", 3); err == nil {
		t.Fatal("ожидалась ошибка для номера вне диапазона")
	}
	if _, err := Select(strings.NewReader("abc\n"), &bytes.Buffer{}, "Select: ", 3); err == nil {
		t.Fatal("ожидалась ошибка для нечислового ввода")
	}
}

// TestSelectEmptyList проверяет ошибку при пустом списке выбора.
func TestSelectEmptyList(t *testing.T) {
	if _, err := Select(strings.NewReader("\n"), &bytes.Buffer{}, "Select: ", 0); err == nil {
		t.Fatal("ожидалась ошибка при пустом списке выбора")
	}
}

// TestConfirm проверяет разбор ответов да/нет и значение по умолчанию.
func TestConfirm(t *testing.T) {
	cases := []struct {
		in   string
		def  bool
		want bool
	}{
		{"y\n", false, true},
		{"yes\n", false, true},
		{"n\n", true, false},
		{"no\n", true, false},
		{"\n", true, true},
		{"\n", false, false},
		{"maybe\n", true, true},
	}
	for _, c := range cases {
		if got := Confirm(strings.NewReader(c.in), &bytes.Buffer{}, "?", c.def); got != c.want {
			t.Errorf("Confirm(%q, def=%v) = %v; want %v", c.in, c.def, got, c.want)
		}
	}
}
