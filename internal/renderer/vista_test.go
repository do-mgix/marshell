package renderer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"marshell/internal/config"
)

func TestVistaBuildArgs(t *testing.T) {
	v := NewVistaRenderer(config.VistaConfig{
		Enabled:    true,
		Binary:     "vista",
		StaticArgs: []string{"--bg", "#11111b", "--margin", "2"},
		PlayArgs:   []string{"--fps", "30"},
	})

	gotStatic := v.BuildStaticArgs(84)
	wantStatic := []string{"--static", "--width", "84", "--format", "md", "--max-chars", "0", "--bg", "#11111b", "--margin", "2"}
	if !reflect.DeepEqual(gotStatic, wantStatic) {
		t.Fatalf("unexpected static args:\n got: %#v\nwant: %#v", gotStatic, wantStatic)
	}

	// Sem --anim explícito em play_args, deve injetar --anim typewriter.
	t.Setenv("SSH_CONNECTION", "")
	gotPlay := v.BuildPlayArgs("/tmp/doc.md")
	wantPlay := []string{"--play", "--anim", "typewriter", "--fps", "30", "/tmp/doc.md"}
	if !reflect.DeepEqual(gotPlay, wantPlay) {
		t.Fatalf("unexpected play args:\n got: %#v\nwant: %#v", gotPlay, wantPlay)
	}

	// Quando --anim, --width e --max-chars já estão configurados pelo usuário, não duplica.
	vCustom := NewVistaRenderer(config.VistaConfig{
		Enabled:    true,
		StaticArgs: []string{"--width", "60", "--format=json", "--max-chars", "500"},
		PlayArgs:   []string{"--anim", "fade", "--fps", "15"},
	})
	gotCustomStatic := vCustom.BuildStaticArgs(100)
	wantCustomStatic := []string{"--static", "--width", "60", "--format=json", "--max-chars", "500"}
	if !reflect.DeepEqual(gotCustomStatic, wantCustomStatic) {
		t.Fatalf("unexpected custom static args:\n got: %#v\nwant: %#v", gotCustomStatic, wantCustomStatic)
	}
	gotCustomPlay := vCustom.BuildPlayArgs("/tmp/doc.json")
	wantCustomPlay := []string{"--play", "--anim", "fade", "--fps", "15", "/tmp/doc.json"}
	if !reflect.DeepEqual(gotCustomPlay, wantCustomPlay) {
		t.Fatalf("unexpected custom play args:\n got: %#v\nwant: %#v", gotCustomPlay, wantCustomPlay)
	}
}

func TestVistaRenderStaticCacheAndFallbackErrors(t *testing.T) {
	tmp := t.TempDir()
	counterFile := filepath.Join(tmp, "count.txt")
	fakeBin := filepath.Join(tmp, "fake-vista")
	script := `#!/bin/sh
echo x >> "` + counterFile + `"
printf '\033[38;2;137;180;250mVISTA[%s]\033[0m\n' "$*"
cat
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake vista: %v", err)
	}

	v := NewVistaRenderer(config.VistaConfig{
		Enabled:    true,
		Binary:     fakeBin,
		StaticArgs: []string{"--margin", "2"},
	})

	out1, err := v.RenderStatic(context.Background(), "# Olá", 72)
	if err != nil {
		t.Fatalf("RenderStatic error: %v", err)
	}
	if !strings.Contains(out1, "--static --width 72 --format md --max-chars 0 --margin 2") || !strings.Contains(out1, "# Olá") {
		t.Fatalf("unexpected RenderStatic output: %q", out1)
	}

	// Segunda chamada idêntica deve usar o cache sem re-executar o binário.
	out2, err := v.RenderStatic(context.Background(), "# Olá", 72)
	if err != nil || out2 != out1 {
		t.Fatalf("expected cached output %q, got %q (err=%v)", out1, out2, err)
	}
	countBytes, _ := os.ReadFile(counterFile)
	if calls := len(strings.Split(strings.TrimSpace(string(countBytes)), "\n")); calls != 1 {
		t.Fatalf("expected 1 subprocess call due to cache, got %d", calls)
	}

	// Desabilitado retorna ErrVistaDisabled.
	v.SetEnabled(false)
	if _, err := v.RenderStatic(context.Background(), "# Olá", 72); err != ErrVistaDisabled {
		t.Fatalf("expected ErrVistaDisabled, got %v", err)
	}

	// Binário inexistente retorna erro limpo (permitindo fallback ao glamour).
	vMissing := NewVistaRenderer(config.VistaConfig{
		Enabled: true,
		Binary:  filepath.Join(tmp, "nao-existe-vista"),
	})
	if _, err := vMissing.RenderStatic(context.Background(), "# Olá", 72); err == nil {
		t.Fatal("expected error for missing vista binary")
	}

	// Binário com falha (exit 1) retorna erro contendo stderr.
	failBin := filepath.Join(tmp, "fail-vista")
	if err := os.WriteFile(failBin, []byte("#!/bin/sh\necho 'vista: boom' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write fail vista: %v", err)
	}
	vFail := NewVistaRenderer(config.VistaConfig{
		Enabled: true,
		Binary:  failBin,
	})
	if _, err := vFail.RenderStatic(context.Background(), "# Olá", 72); err == nil || !strings.Contains(err.Error(), "vista: boom") {
		t.Fatalf("expected error with stderr detail, got %v", err)
	}
}

func TestVistaPreparePlayContentCmd(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "fake-vista")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake vista: %v", err)
	}

	v := NewVistaRenderer(config.VistaConfig{
		Enabled:  true,
		Binary:   fakeBin,
		PlayArgs: []string{"--fps", "24"},
	})
	t.Setenv("SSH_CONNECTION", "")
	cmd, tmpPath, err := v.PreparePlayContentCmd("# Resposta\nConteúdo")
	if err != nil {
		t.Fatalf("PreparePlayContentCmd error: %v", err)
	}
	defer os.Remove(tmpPath)

	data, err := os.ReadFile(tmpPath)
	if err != nil || string(data) != "# Resposta\nConteúdo" {
		t.Fatalf("unexpected temp file content: %q (err=%v)", string(data), err)
	}
	wantArgs := []string{fakeBin, "--play", "--anim", "typewriter", "--fps", "24", tmpPath}
	if !reflect.DeepEqual(cmd.Args, wantArgs) {
		t.Fatalf("unexpected play cmd args:\n got: %#v\nwant: %#v", cmd.Args, wantArgs)
	}
}

func TestTypewriterSlicePreservesANSIAndGeometry(t *testing.T) {
	frame := "\x1b[38;2;137;180;250;48;2;17;17;27mOlá Mundo\x1b[0m"
	if got := CountVisibleNonSpace(frame); got != 8 {
		t.Fatalf("expected 8 visible non-space chars, got %d", got)
	}

	half := TypewriterSlice(frame, 3)
	wantHalf := "\x1b[38;2;137;180;250;48;2;17;17;27mOlá      \x1b[0m"
	if half != wantHalf {
		t.Fatalf("unexpected typewriter slice:\n got: %q\nwant: %q", half, wantHalf)
	}

	full := TypewriterSlice(frame, 100)
	if full != frame {
		t.Fatalf("expected full frame unchanged:\n got: %q\nwant: %q", full, frame)
	}
}

func TestFormatShellOutputAsMarkdown(t *testing.T) {
	raw := "\x1b[34mcmd\x1b[0m\r\nREADME.md\n```bloco```\n"
	got := FormatShellOutputAsMarkdown("ls -la", raw)

	if strings.Contains(got, "\x1b[") {
		t.Fatalf("expected ANSI codes stripped, got %q", got)
	}
	if !strings.HasPrefix(got, "### $ ls -la\n\n````\n") || !strings.HasSuffix(got, "\n````") {
		t.Fatalf("expected expanded 4-backtick fence with command header, got:\n%s", got)
	}
	if !strings.Contains(got, "cmd\nREADME.md\n```bloco```") {
		t.Fatalf("expected preserved line breaks and stripped text, got:\n%s", got)
	}

	empty := FormatShellOutputAsMarkdown("true", "   \n")
	if !strings.Contains(empty, "(sem saída)") {
		t.Fatalf("expected placeholder for empty shell output, got:\n%s", empty)
	}
}

func TestVistaBuildStaticArgsWithHeight(t *testing.T) {
	v := NewVistaRenderer(config.VistaConfig{
		Enabled: true,
		Binary:  "vista",
	})
	got := v.BuildStaticArgsWithHeight(90, 22)
	want := []string{"--static", "--width", "90", "--height", "22", "--format", "md", "--max-chars", "0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected static args with height:\n got: %#v\nwant: %#v", got, want)
	}

	// Não duplica --height se o usuário já passou em static_args.
	vCustom := NewVistaRenderer(config.VistaConfig{
		Enabled:    true,
		StaticArgs: []string{"--height", "15"},
	})
	gotCustom := vCustom.BuildStaticArgsWithHeight(90, 22)
	wantCustom := []string{"--static", "--width", "90", "--format", "md", "--max-chars", "0", "--height", "15"}
	if !reflect.DeepEqual(gotCustom, wantCustom) {
		t.Fatalf("unexpected custom height args:\n got: %#v\nwant: %#v", gotCustom, wantCustom)
	}
}

func TestPaginateShellBufferPreservesPage1AndAllLines(t *testing.T) {
	var buf1 strings.Builder
	for i := 1; i <= 30; i++ {
		buf1.WriteString("linha-shell-")
		buf1.WriteString(strings.Repeat("x", 3))
		buf1.WriteByte('\n')
	}
	pagesA := PaginateShellBuffer("ls -la", buf1.String(), 80, 14, nil)
	if len(pagesA) < 3 {
		t.Fatalf("expected at least 3 pages for 30 lines at height 14, got %d", len(pagesA))
	}
	if !strings.Contains(pagesA[0], "### $ ls -la") {
		t.Fatalf("expected command header on page 1, got:\n%s", pagesA[0])
	}
	if strings.Contains(pagesA[1], "### $ ls -la") {
		t.Fatalf("did not expect repeated command header on page 2, got:\n%s", pagesA[1])
	}

	// Ao acrescentar mais 40 linhas no buffer, a Página 1 DEVE permanecer idêntica (permite travar Página 1!).
	var buf2 strings.Builder
	buf2.WriteString(buf1.String())
	for i := 31; i <= 70; i++ {
		buf2.WriteString("linha-nova-streaming\n")
	}
	pagesB := PaginateShellBuffer("ls -la", buf2.String(), 80, 14, nil)
	if len(pagesB) <= len(pagesA) {
		t.Fatalf("expected more pages after streaming growth: before=%d after=%d", len(pagesA), len(pagesB))
	}
	if pagesB[0] != pagesA[0] {
		t.Fatalf("page 1 must stay immutable once full!\nA:\n%s\nB:\n%s", pagesA[0], pagesB[0])
	}
}

func TestPaginateMarkdownBufferClosesAndReopensCodeFences(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Titulo\n\n```go\n")
	for i := 1; i <= 25; i++ {
		sb.WriteString("fmt.Println(\"linha\")\n")
	}
	sb.WriteString("```\n")

	pages := PaginateMarkdownBuffer(sb.String(), 80, 12, nil)
	if len(pages) < 3 {
		t.Fatalf("expected at least 3 markdown pages, got %d", len(pages))
	}
	for i, p := range pages {
		if strings.Count(p, "```")%2 != 0 {
			t.Fatalf("page %d has unbalanced code fence:\n%s", i+1, p)
		}
	}
}
