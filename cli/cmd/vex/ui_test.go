package main

import (
	"strings"
	"testing"
)

func TestUISteps(t *testing.T) {
	var out strings.Builder
	u := newUI(&out)
	u.plan([2]string{"add", "Add to fleet"}, [2]string{"trust", "Wait for server to trust it"},
		[2]string{"boot", "Boot installer"}, [2]string{"install", "Install NixOS"})
	u.done("add", "Added to fleet", "abc1234")
	if u.find("trust").state != stepActive {
		t.Fatal("done did not start the next step")
	}
	u.skip("trust", "server not ready; building on the machine")
	u.drop("trust") // finished: stays
	u.drop("boot")  // pending: goes
	if u.find("trust") == nil || u.find("boot") != nil || u.find("install").state != stepActive {
		t.Fatalf("steps: %+v %+v", u.find("trust"), u.find("install"))
	}
	tailWriter{u}.Write([]byte("copying path '/nix/store/a'\r\x1b[2Kcopying path '/nix/store/b'\n"))
	if u.tail != "copying path '/nix/store/b'" {
		t.Fatalf("tail %q", u.tail)
	}
	block := strings.Join(u.block(), "\n")
	for _, want := range []string{"✔  Added to fleet", "abc1234", "!  server not ready", "Install NixOS", "│ copying path '/nix/store/b'", "2 of 3"} {
		if !strings.Contains(block, want) {
			t.Errorf("block lacks %q:\n%s", want, block)
		}
	}
	u.finish(nil)
	if !strings.Contains(out.String(), "✔  Added to fleet  abc1234") || !strings.Contains(out.String(), "!  server not ready") {
		t.Fatalf("plain output:\n%s", out.String())
	}
}

func TestUIFinishFails(t *testing.T) {
	var out strings.Builder
	u := newUI(&out)
	u.plan([2]string{"install", "Install NixOS"})
	u.finish(errFake)
	if u.find("install").state != stepFailed || !strings.Contains(out.String(), "✘  Install NixOS") {
		t.Fatalf("%s", out.String())
	}
}

func TestUIFinishTwice(t *testing.T) {
	var out strings.Builder
	u := newUI(&out)
	u.live, u.width = true, 80
	u.plan([2]string{"install", "Install NixOS"})
	u.done("install", "NixOS installed", "")
	u.finish(nil)
	before := out.Len()
	u.finish(nil)
	if after := out.String()[before:]; after != "" {
		t.Errorf("the second finish drew %q", after)
	}
}

var errFake = &fakeErr{}

type fakeErr struct{}

func (*fakeErr) Error() string { return "boom" }
