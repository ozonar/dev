package rag

import "testing"

func TestParseGitignoreMatches(t *testing.T) {
	g := parseGitignore("# comment\n\n/var/\nstorage\n.phpunit.result.cache\n.aider*\n/public/data/img\n*.min.js\n")
	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"var", true, true},
		{"var/log/dev.log", false, true},
		{"src/var", true, false}, // /var/ привязан к корню
		{"storage", true, true},
		{"src/storage", true, true}, // без слэша — в любом каталоге
		{"src/storage/file.txt", false, true},
		{".phpunit.result.cache", false, true},
		{".aider.tags.cache.v3", true, true},
		{"public/data/img", true, true},
		{"public/data/img/photo.png", false, true},
		{"app.min.js", false, true},
		{"src/app.min.js", false, true},
		{"src/main.go", false, false},
		{"public/data/js/go.js", false, false},
	}
	for _, c := range cases {
		if _, got := g.match(c.path, c.isDir); got != c.want {
			t.Errorf("match(%q, dir=%v) = %v, want %v", c.path, c.isDir, got, c.want)
		}
	}
}

func TestParseGitignoreNegation(t *testing.T) {
	g := parseGitignore("*.log\n!keep.log\n")
	if _, ignored := g.match("app.log", false); !ignored {
		t.Error("app.log must be ignored")
	}
	if _, ignored := g.match("keep.log", false); ignored {
		t.Error("keep.log must be re-included by !keep.log")
	}
}

func TestParseGitignoreSkipsCommentsAndBlanks(t *testing.T) {
	g := parseGitignore("\n# just a comment\n   \n")
	if len(g.patterns) != 0 {
		t.Errorf("got %d patterns, want 0", len(g.patterns))
	}
}

func TestGitignoreStackScopes(t *testing.T) {
	stack := &gitignoreStack{}
	stack.push(gitignoreScope{dir: "", rules: parseGitignore("/build\n")})
	stack.push(gitignoreScope{dir: "sub", rules: parseGitignore("keep\n")})

	if !stack.match("build", true) {
		t.Error("root /build must be ignored")
	}
	if stack.match("sub/build", true) {
		t.Error("sub/build must not be matched by root /build")
	}
	if !stack.match("sub/keep", false) {
		t.Error("sub/keep must be ignored by sub/.gitignore")
	}
}

func TestParseGitignoreDoubleStar(t *testing.T) {
	g := parseGitignore("**/node_modules\nfoo/**\n")
	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"node_modules", true, true},
		{"a/node_modules", true, true},
		{"a/b/node_modules", true, true},
		{"foo", true, true},
		{"foo/bar", true, true},
		{"foo/bar/baz", false, true},
		{"bar/foo", true, false},
		{"other", false, false},
	}
	for _, c := range cases {
		if _, got := g.match(c.path, c.isDir); got != c.want {
			t.Errorf("match(%q, dir=%v) = %v, want %v", c.path, c.isDir, got, c.want)
		}
	}
}

func TestParseGitignoreCRLF(t *testing.T) {
	g := parseGitignore("storage\r\n*.min.js\r\n")
	if _, ignored := g.match("storage", true); !ignored {
		t.Error("storage must be ignored when .gitignore uses CRLF")
	}
	if _, ignored := g.match("app.min.js", false); !ignored {
		t.Error("app.min.js must be ignored when .gitignore uses CRLF")
	}
}
