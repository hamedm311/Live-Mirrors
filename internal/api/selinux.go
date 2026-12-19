package api

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// SELinuxEnabled reports whether the kernel runs SELinux (enforcing or
// permissive): selinuxfs is only mounted then.
func SELinuxEnabled() bool {
	_, err := os.Stat("/sys/fs/selinux/enforce")
	return err == nil
}

// labelRoot gives a mirror root the httpd_sys_content_t label in the
// background (restorecon of a large existing tree takes a while). Without it
// nginx can not read the files under SELinux.
func (s *Server) labelRoot(mirrorID, root string) {
	if len(s.SELinuxHelper) == 0 || !SELinuxEnabled() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		args := append(append([]string{}, s.SELinuxHelper[1:]...), "label", root)
		out, err := exec.CommandContext(ctx, s.SELinuxHelper[0], args...).CombinedOutput()
		if err != nil {
			s.Log.Error("SELinux labelling of the mirror root failed; nginx may not be able to serve it",
				"mirror", mirrorID, "root", root, "err", err, "output", strings.TrimSpace(string(out)))
			return
		}
		s.Log.Info("mirror root labelled for SELinux", "mirror", mirrorID, "root", root)
	}()
}
