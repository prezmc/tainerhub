package wire

import (
	"reflect"
	"strings"
	"testing"
)

func TestRestrictedIncludesAllowsOwnFiles(t *testing.T) {
	compose := `
include:
  - inc.yaml
  - path: [parts/db.yaml]
    env_file: [.env, parts/db.env]
x-base: &base
  extends: {file: base.yaml, service: base}
services:
  web:
    extends:
      file: base.yaml
      service: base
  merged:
    <<: *base
  local:
    extends: web
`
	files := map[string][]byte{
		"inc.yaml":        []byte("services: {a: {image: alpine}}\n"),
		"base.yaml":       []byte("services: {base: {image: alpine}}\n"),
		"parts/db.yaml":   []byte("include: [more.yaml]\nservices: {db: {image: postgres, extends: {file: ../base.yaml, service: base}}}\n"),
		"parts/more.yaml": []byte("services: {m: {image: alpine}}\n"),
		"parts/db.env":    []byte("A=1\n"),
	}
	reads, problems := RestrictedIncludes([]byte(compose), files)
	if len(problems) != 0 {
		t.Fatalf("own files refused: %v", problems)
	}
	if !reflect.DeepEqual(reads, []string{"parts/.env"}) {
		t.Fatalf("reads = %v", reads)
	}
}

func TestRestrictedIncludesRefusesOthers(t *testing.T) {
	files := map[string][]byte{
		"inc.yaml":     []byte("services: {a: {image: alpine}}\n"),
		"sub/inc.yaml": []byte("include: [../data/evil.yaml]\n"),
		"sub/ext.yaml": []byte("services: {x: {extends: {file: /etc/compose.yaml, service: x}}}\n"),
	}
	cases := map[string]struct{ compose, want string }{
		"data file":        {"include: [data/evil.yaml]\n", "include data/evil.yaml isn't one of the stack's own files"},
		"absolute":         {"include: [/opt/x/compose.yaml]\n", "must be one of the stack's own files"},
		"outside":          {"include: [../other/compose.yaml]\n", "outside the stack's folder"},
		"variable":         {"include:\n  - ${INC}\n", "can't use variables"},
		"remote":           {"include: [oci://example.com/x]\n", "must be one of the stack's own files"},
		"project dir":      {"include: [{path: inc.yaml, project_directory: data}]\n", "project_directory isn't allowed"},
		"env outside":      {"include: [{path: inc.yaml, env_file: data/x.env}]\n", "env_file data/x.env isn't one of the stack's own files"},
		"extends data":     {"services: {a: {extends: {file: data/x.yaml, service: a}}}\n", "extends file data/x.yaml"},
		"nested include":   {"include: [sub/inc.yaml]\n", "sub/inc.yaml: include ../data/evil.yaml"},
		"nested extends":   {"services: {a: {extends: {file: sub/ext.yaml, service: x}}}\n", "sub/ext.yaml: service x: extends file /etc/compose.yaml"},
		"merge key":        {"x-e: &e\n  extends: {file: data/x.yaml, service: a}\nservices: {a: {<<: *e}}\n", "extends file data/x.yaml"},
		"second document":  {"services: {}\n---\ninclude: [data/x.yaml]\n", "include data/x.yaml"},
		"not yaml":         {"services: [\n", "isn't readable YAML"},
		"include not list": {"include: inc.yaml\n", "include must be a list"},
	}
	for name, tc := range cases {
		_, p := RestrictedIncludes([]byte(tc.compose), files)
		if len(p) == 0 || !strings.Contains(strings.Join(p, "; "), tc.want) {
			t.Errorf("%s: problems %v, want one mentioning %q", name, p, tc.want)
		}
	}
}
