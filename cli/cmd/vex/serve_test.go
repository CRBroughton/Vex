package main

import (
	"strings"
	"testing"
)

func TestShellWords(t *testing.T) {
	cases := map[string]string{
		`add desk git`:                         "add|desk|git",
		`  set desk agent.operation   boot `:   "set|desk|agent.operation|boot",
		`set desk git.userName "Ada Lovelace"`: "set|desk|git.userName|Ada Lovelace",
		`set desk x '{"a": 1}'`:                `set|desk|x|{"a": 1}`,
		`set desk x a\ b`:                      "set|desk|x|a b",
		`set desk x ''`:                        "set|desk|x|",
		`status; rm -rf /`:                     "status;|rm|-rf|/",
	}
	for in, want := range cases {
		got, err := shellWords(in)
		if err != nil || strings.Join(got, "|") != want {
			t.Errorf("%s: got %q %v, want %s", in, got, err, want)
		}
	}
	if _, err := shellWords(`set "unclosed`); err == nil {
		t.Error("unfinished quote accepted")
	}
}
