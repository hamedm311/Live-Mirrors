package pathutil

import "testing"

func TestValidateRequestPath(t *testing.T) {
	ok := []string{"/a", "/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz", "/dir with space/f", "/فایل.zip"}
	bad := []string{"", "a", "/", "/dir/", "/a/../b", "/a//b", "/./a", "/.lm-tmp/x", "/a/.lm-tmp", "/a\x00b", "/a\nb", "/a/.."}
	for _, p := range ok {
		if _, err := ValidateRequestPath(p); err != nil {
			t.Errorf("%q rejected: %v", p, err)
		}
	}
	for _, p := range bad {
		if _, err := ValidateRequestPath(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestFSPath(t *testing.T) {
	got, err := FSPath("/mnt/directadmin", "/services/x.tgz")
	if err != nil || got != "/mnt/directadmin/services/x.tgz" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := FSPath("/mnt/directadmin", "/../etc/passwd"); err == nil {
		t.Fatal("escape accepted")
	}
}
