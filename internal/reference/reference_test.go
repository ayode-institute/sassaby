// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package reference

import (
	"errors"
	"syscall"
	"testing"
)

func TestReferences(t *testing.T) {
	for _, s := range []string{`@pets`, `@pets[003].name`, `@pets[0]["first.name"]`, `@pets[0][""]`, `@pets[0]["first\nname"]=abc`} {
		if _, e := Parse(s); e != nil {
			t.Fatalf("%s: %v", s, e)
		}
	}
	for _, s := range []string{`@`, `@pets_2`, `@-pets`, `@pets-`, `@-`, `@Péts`, `@pets.name`, `@pets.name=abc`, `@pets[abc]`, `@pets[1`, `@pets..name`, `@pets=`, `@pets[0]["_x"]`, `@pets[0]["tags[0]"]`, `@pets[0]["\uD800"]`} {
		if _, e := Parse(s); !errors.Is(e, syscall.EINVAL) {
			t.Fatalf("%s: %v", s, e)
		}
	}
	if _, e := Parse(`@pets[-1]`); !errors.Is(e, syscall.ENOENT) {
		t.Fatal(e)
	}
}
func FuzzReference(f *testing.F) {
	for _, s := range []string{`@x[0].a`, `@x[0]["a"]=abc`, `@x["`, `@x[1]`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { _, _ = Parse(s) })
}

func TestVersionSeparator(t *testing.T) {
	for _, name := range []string{"@pets=abc123", "@pets[3].name=abc123"} {
		r, err := Parse(name)
		if err != nil || r.Version != "abc123" {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
	}
	for _, name := range []string{"@pets!abc123", "@pets~abc123", "@pets=", "@pets=abc=def", "@pets(3)", `@pets[0]["a=b"]`} {
		if _, err := Parse(name); !errors.Is(err, syscall.EINVAL) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestCountReferences(t *testing.T) {
	for _, name := range []string{"@pets._count", "@pets._count=abc", "@pets[_count]", "@pets[_count]=abc"} {
		r, err := Parse(name)
		if err != nil || !r.Selected() || r.Count == r.Append {
			t.Fatal(name, r, err)
		}
	}
	for _, name := range []string{"@pets[0]._count", "@pets[_count].name", "@pets._count[0]", "@pets[_count][0]", "@pets._counts", "@pets[_count]=", `@pets[0]["_count"]`} {
		if _, err := Parse(name); !errors.Is(err, syscall.EINVAL) {
			t.Fatal(name, err)
		}
	}
}

func TestAlphanumericBaseNames(t *testing.T) {
	for _, base := range []string{"@Pets", "@pets2", "@PETS123", "@123", "@2Pets", "@Pets-2", "@2026-11-26", "@a--b"} {
		for _, suffix := range []string{"", "[3].name", "._count", "[_count]", "=abc", "[0]=abc"} {
			r, err := Parse(base + suffix)
			if err != nil || r.Base != base {
				t.Fatalf("%s: %+v %v", base+suffix, r, err)
			}
		}
	}
}

func TestRunDirectoryNames(t *testing.T) {
	for _, name := range []string{"alpha-host", "20261126", "183605s001122Z-123-worker", "agent_role"} {
		if !Directory(name) {
			t.Fatalf("refused %q", name)
		}
	}
	for _, name := range []string{"", ".", "..", "host.example", "183605.001122Z", "a/b", "@events", "a[b]", "a=b", "a b"} {
		if Directory(name) {
			t.Fatalf("accepted %q", name)
		}
	}
}
