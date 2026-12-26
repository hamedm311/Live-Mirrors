package node_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The daemon may call the root helpers with any argument, so they refuse
// everything unexpected before they touch the system.
func TestRootHelpersRefuse(t *testing.T) {
	for _, args := range [][]string{
		{"livemirror-root"}, {"livemirror-root", "create"}, {"livemirror-root", "delete", "/mnt/a"},
		{"livemirror-root", "create", "relative"}, {"livemirror-root", "create", "/"}, {"livemirror-root", "create", "/etc"},
		{"livemirror-root", "create", "/etc/cron.d"}, {"livemirror-root", "create", "/mnt/../etc/x"}, {"livemirror-root", "create", "/mnt/a/"},
		{"livemirror-root", "create", "/mnt/a b"}, {"livemirror-root", "create", "/mnt/$(id)"}, {"livemirror-root", "create", "/mnt/a\n/mnt/b"},
		{"livemirror-root", "create", "/root/x"}, {"livemirror-root", "create", "/usr/local/x"}, {"livemirror-root", "create", "/var/lib/mysql"},
		{"livemirror-root", "create", "/var/lib/cloud/scripts/per-boot"}, {"livemirror-root", "create", "/var/lib/x"},
		{"livemirror-root", "create", "/home/x"}, {"livemirror-root", "create", "/opt/x"}, {"livemirror-root", "create", "/mntx/a"},
		{"livemirror-root", "create", "/tmp/x"}, {"livemirror-root", "create", "/opt/livemirror/x"},
		{"livemirror-node-update"}, {"livemirror-node-update", "latest"}, {"livemirror-node-update", "v1.2"}, {"livemirror-node-update", "--version"},
		{"livemirror-node-update", "v1.2.3;id"}, {"livemirror-node-update", "v1.2.3\nv9.9.9"}, {"livemirror-node-update", "v1.2.3", "--yes"},
		{"livemirror-cert", "export", "../../etc"}, {"livemirror-cert", "export", "a/b.com"}, {"livemirror-cert", "export", "x.com\ny.com"},
		{"livemirror-cert", "import", "../x"}, {"livemirror-cert", "import", "A B"}, {"livemirror-cert", "import", "-rf"},
		{"livemirror-cert", "remove", ".."}, {"livemirror-cert", "remove", "a/../../b"}, {"livemirror-cert", "remove", "a", "b"},
	} {
		cmd := exec.Command("sh", append([]string{"../../deploy/" + args[0]}, args[1:]...)...)
		cmd.Stdin = strings.NewReader("")
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 {
			t.Errorf("%q was not refused: %v %s", args, err, out)
		}
	}
}

// sudo-rs (Ubuntu 25.10 and later) refuses the whole file for an unknown
// setting and knows wildcards in arguments only in part.
func TestSudoersSuitsSudoRs(t *testing.T) {
	b, err := os.ReadFile("../../deploy/sudoers.livemirror")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "#") && (strings.ContainsAny(line, "*?[") || strings.HasPrefix(line, "Defaults")) {
			t.Errorf("sudo-rs does not understand: %s", line)
		}
	}
}
