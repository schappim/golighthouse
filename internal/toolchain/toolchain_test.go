package toolchain

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestSatisfies(t *testing.T) {
	cases := []struct {
		have, engines string
		want          bool
	}{
		{"22.15.1", ">=22.19", false},
		{"22.19.0", ">=22.19", true},
		{"26.14.0", ">=22.19", true},
		{"20.11.0", "^20.9 || >=22", true},
		{"21.0.0", "^20.9 || >=22", false},
		{"18.0.0", "", true},
		{"18.0.0", "something odd", true},
	}
	for _, c := range cases {
		if got := satisfies(c.have, c.engines); got != c.want {
			t.Errorf("satisfies(%q, %q)=%v, want %v", c.have, c.engines, got, c.want)
		}
	}
}

func TestUnzipRefusesToEscape(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	f, _ := os.Create(archive)
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{"top/ok.txt": "ok", "top/../../evil.txt": "evil", "/abs.txt": "abs"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
	dest := filepath.Join(dir, "out")
	if err := unzip(archive, dest, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "ok.txt")); err != nil {
		t.Error("ok.txt was not extracted")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); err == nil {
		t.Error("an entry escaped the destination directory")
	}
}

func TestInspectWithEmptyCache(t *testing.T) {
	tools := Inspect(Options{Home: t.TempDir()})
	if tools.LighthouseCLI != "" || tools.LighthouseVersion != "" {
		t.Errorf("lighthouse reported in an empty cache: %+v", tools)
	}
}
