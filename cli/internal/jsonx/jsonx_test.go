package jsonx

import (
	"strings"
	"testing"
)

// A vex.json as `jq .` writes it survives a parse and marshal byte for
// byte, so edits never reformat or reorder a file.
func TestRoundTrip(t *testing.T) {
	in := `{
  "host": "server",
  "users": [
    "me"
  ],
  "modules": {
    "zeta": {},
    "alpha": {
      "port": 5000,
      "ratio": 1.5,
      "url": "http://a/<b>&c",
      "off": false,
      "none": null,
      "list": []
    }
  }
}
`
	v, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if out := string(Marshal(v)); out != in {
		t.Fatalf("round trip changed the file:\n%s", out)
	}
}

func TestEditKeepsOrder(t *testing.T) {
	v, _ := Parse([]byte(`{"b": 1, "a": 2, "c": 3}`))
	o := v.(*Object)
	o.Set("a", "two")
	o.Set("d", true)
	o.Delete("b")
	want := "{\n  \"a\": \"two\",\n  \"c\": 3,\n  \"d\": true\n}\n"
	if got := string(Marshal(o)); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{`{"a": 1} {}`, `{"a": 1, "a": 2}`, `{"a": `} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: want an error", strings.TrimSpace(in))
		}
	}
}
