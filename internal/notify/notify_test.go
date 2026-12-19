package notify

import "testing"

func TestParse(t *testing.T) {
	ev, err := Parse([]byte(`<190>Dec 19 12:00:00 livemirror: {"v":1,"server":"directadmin.hostbaran.com","host":"directadmin.hostbaran.com","uri":"/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz","upstream":"200","status":"200"}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Server != "directadmin.hostbaran.com" || ev.URI != "/services/ioncube_14.4.0/ioncube_loaders_lin_aarch64.tar.gz" {
		t.Fatalf("%+v", ev)
	}
	for _, bad := range []string{"no json", `<1>x: {"v":1}`, "<1>x: {\"uri\":\"/\xff\"}"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
