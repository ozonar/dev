package db

import (
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestSanitizePostgresDSN(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
		check   func(t *testing.T, got string)
	}{
		{
			name: "удаляет параметры Doctrine",
			raw:  "postgresql://open_user:secret@127.0.0.1:5432/ozonar?serverVersion=16&charset=utf8",
			check: func(t *testing.T, got string) {
				u, err := url.Parse(got)
				if err != nil {
					t.Fatalf("не удалось разобрать результат %q: %v", got, err)
				}
				q := u.Query()
				if q.Has("serverVersion") || q.Has("charset") {
					t.Fatalf("чужие параметры не удалены: %q", got)
				}
				if u.User.Username() != "open_user" {
					t.Errorf("потеряно имя пользователя: %q", got)
				}
				if pass, _ := u.User.Password(); pass != "secret" {
					t.Errorf("потерян пароль: %q", got)
				}
				if u.Host != "127.0.0.1:5432" || u.Path != "/ozonar" {
					t.Errorf("искажены хост или база: %q", got)
				}
			},
		},
		{
			name: "сохраняет поддерживаемые pgx параметры",
			raw:  "postgresql://user:pass@localhost:5432/app?sslmode=disable&serverVersion=16&charset=utf8",
			check: func(t *testing.T, got string) {
				u, err := url.Parse(got)
				if err != nil {
					t.Fatalf("не удалось разобрать результат %q: %v", got, err)
				}
				q := u.Query()
				if value := q.Get("sslmode"); value != "disable" {
					t.Errorf("потерян sslmode: %q", value)
				}
				if q.Has("serverVersion") || q.Has("charset") {
					t.Errorf("чужие параметры не удалены: %q", got)
				}
			},
		},
		{
			name: "строка без чужих параметров не изменяется",
			raw:  "postgresql://user:pass@localhost:5432/app?sslmode=require",
			check: func(t *testing.T, got string) {
				const want = "postgresql://user:pass@localhost:5432/app?sslmode=require"
				if got != want {
					t.Errorf("ожидалась исходная строка %q, получено %q", want, got)
				}
			},
		},
		{
			name:    "некорректный URL даёт ошибку",
			raw:     "postgresql://user:pass@127.0.0.1:bad/app",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sanitizePostgresDSN(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ожидалась ошибка для %q", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			tc.check(t, got)
		})
	}
}

// TestSanitizedDSNHasNoForeignRuntimeParams проверяет, что после санитизации
// pgx не передаёт чужие параметры в startup-сообщение серверу.
func TestSanitizedDSNHasNoForeignRuntimeParams(t *testing.T) {
	const raw = "postgresql://open_user:secret@127.0.0.1:5432/ozonar?serverVersion=16&charset=utf8"

	sanitized, err := sanitizePostgresDSN(raw)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}

	cfg, err := pgx.ParseConfig(sanitized)
	if err != nil {
		t.Fatalf("pgx не смог разобрать DSN %q: %v", sanitized, err)
	}
	for _, name := range postgresURLForeignParams {
		if _, ok := cfg.RuntimeParams[name]; ok {
			t.Errorf("параметр %q попал в RuntimeParams", name)
		}
	}
	if cfg.User != "open_user" || cfg.Database != "ozonar" {
		t.Errorf("искажены пользователь или база: user=%q database=%q", cfg.User, cfg.Database)
	}
}

func TestMaskURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "скрывает пароль",
			raw:  "postgresql://open_user:open_password_47457d@127.0.0.1:5432/ozonar?serverVersion=16&charset=utf8",
			want: "postgresql://open_user:xxxxx@127.0.0.1:5432/ozonar?serverVersion=16&charset=utf8",
		},
		{
			name: "без пароля не изменяется",
			raw:  "postgresql://open_user@127.0.0.1:5432/ozonar",
			want: "postgresql://open_user@127.0.0.1:5432/ozonar",
		},
		{
			name: "некорректный URL не изменяется",
			raw:  "postgresql://open_user@127.0.0.1:bad/app",
			want: "postgresql://open_user@127.0.0.1:bad/app",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := maskURL(tc.raw); got != tc.want {
				t.Errorf("maskURL(%q) = %q, ожидалось %q", tc.raw, got, tc.want)
			}
		})
	}
}
