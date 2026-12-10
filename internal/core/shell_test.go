package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellEnvEdgeCases(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)

	// Pre-populate stale variables in the parent environment so we verify
	// that shell commands without a file context (or via B <...) overwrite
	// them with empty strings instead of inheriting stale values.
	t.Setenv("samfile", "stale")
	t.Setenv("samline", "99")
	t.Setenv("samcol", "99")
	t.Setenv("samdot", "#9,#9")
	t.Setenv("samword", "stale")
	t.Setenv("sammod", "1")

	longWord := strings.Repeat("a", maxSamWord+5)
	if err := os.WriteFile(filepath.Join(dir, "edge.txt"),
		[]byte(longWord+"\n"+string([]byte{'o', 'k', 0xff, 'x', '\n'})), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("hi\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	script := strings.Join([]string{
		// Oversized identifier at caret and oversized single-line selection both yield empty samword.
		"#5 {",
		`!printf 'longcaret=[%s]\n' "$samword"`,
		"}",
		"#0,#1025 {",
		`!printf 'longsel=[%s]\n' "$samword"`,
		"}",
		// Selection of exactly maxSamWord runes succeeds.
		"#0,#1024 {",
		`!printf 'maxsel=%d\n' "${#samword}"`,
		"}",
		// Raw non-UTF-8 byte stops word expansion and blanks selection.
		"2-#0+#1 {",
		`!printf 'rawcaret=[%s]\n' "$samword"`,
		"}",
		"2-#0+#0,2-#0+#4 {",
		`!printf 'rawsel=[%s]\n' "$samword"`,
		"}",
		// B <command runs against temporary flist and clears stale vars.
		`B <sh -c 'printf "flist=[%s,%s,%s,%s,%s,%s]\n" "$samfile" "$samline" "$samcol" "$samdot" "$samword" "$sammod" >&2; echo other.txt'`,
		// Closing all files clears stale vars too.
		"D other.txt",
		"D edge.txt",
		`!printf 'nofile=[%s,%s,%s,%s,%s,%s]\n' "$samfile" "$samline" "$samcol" "$samdot" "$samword" "$sammod"`,
		"q",
		"",
	}, "\n")

	var out, errb bytes.Buffer
	status := Run(Config{Line: true, Files: []string{"edge.txt"}}, strings.NewReader(script), &out, &errb)
	if status != "0" {
		t.Fatalf("status = %q, stderr:\n%s", status, errb.String())
	}
	wantOut := strings.Join([]string{
		"longcaret=[]",
		"longsel=[]",
		"maxsel=1024",
		"rawcaret=[ok]",
		"rawsel=[]",
		"nofile=[,,,,,]",
		"",
	}, "\n")
	if out.String() != wantOut {
		t.Errorf("stdout:\n%s\nwant:\n%s", out.String(), wantOut)
	}
	if !strings.Contains(errb.String(), "flist=[,,,,,]\n") {
		t.Errorf("stderr did not clear stale vars in B <command:\n%s", errb.String())
	}
}
