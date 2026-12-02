package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestMCPArgs(t *testing.T) {
	tool := &mcpTools[0]
	args, err := tool.cmdArgs(map[string]any{"url": "https://example.com", "only": []any{"dnsAid", "webMcp"}, "all_pages": true, "max_pages": float64(5), "no_browser": false})
	if err != nil {
		t.Fatal(err)
	}
	want := "agent --all-pages --only=dnsAid --only=webMcp --max-pages=5 --json -- https://example.com"
	if got := strings.Join(args, " "); got != want {
		t.Errorf("args:\n got %s\nwant %s", got, want)
	}
	if _, err := tool.cmdArgs(map[string]any{}); err == nil {
		t.Error("a missing url should be an error")
	}
}

// Every flag an MCP tool passes must exist on the command it runs.
func TestMCPToolsMatchCLI(t *testing.T) {
	a := &app{version: "test"}
	root := a.rootCmd()
	for _, tool := range mcpTools {
		cmd, _, err := root.Find(tool.Cmd[:1])
		if err != nil || cmd == root {
			t.Errorf("%s: no command %q", tool.Name, tool.Cmd[0])
			continue
		}
		flags := tool.Cmd[1:]
		for _, p := range tool.Params {
			if p.Flag != "" {
				flags = append(flags, p.Flag)
			}
		}
		for _, f := range flags {
			if lookup(cmd, strings.TrimPrefix(f, "--")) == nil {
				t.Errorf("%s: command %q has no flag %s", tool.Name, cmd.Name(), f)
			}
		}
	}
}

func lookup(cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	return cmd.InheritedFlags().Lookup(name)
}

func TestMCPServer(t *testing.T) {
	var ran []string
	srv := &mcpServer{version: "test", run: func(ctx context.Context, args []string) (string, error) {
		ran = args
		return `{"ok":true}`, nil
	}}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_checks","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	}, "\n")
	var out bytes.Buffer
	if err := srv.serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d replies:\n%s", len(lines), out.String())
	}
	var list struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &list); err != nil || len(list.Result.Tools) != len(mcpTools) {
		t.Errorf("tools/list: %v %s", err, lines[1])
	}
	if strings.Join(ran, " ") != "checks --json" || !strings.Contains(lines[2], `ok`) {
		t.Errorf("ran %v, reply %s", ran, lines[2])
	}
	if !strings.Contains(lines[3], "unknown tool") {
		t.Errorf("unknown tool reply: %s", lines[3])
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"agent"}, {"agent", "x.test", "--only", "nope"}, {"lighthouse", "x.test", "--preset", "tv"}, {"scan", "x.test", "--min-score", "speed=1"}, {"agent", "ftp://x.test"}} {
		a := &app{version: "test", out: &bytes.Buffer{}, errOut: &bytes.Buffer{}}
		root := a.rootCmd()
		root.SetArgs(args)
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		err := root.Execute()
		if _, ok := err.(usageError); !ok {
			t.Errorf("%v: want a usage error, got %v", args, err)
		}
	}
}
