// Package contracttest writes the JSON fixtures the web build checks its API types against, and
// fails a Go test when a fixture no longer matches what the daemon sends. The tests are the only
// writer, under make contract. One fixture, notifications.json, also ships: the app reads it.
package contracttest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// View is one response shape as the web checks it: every key it can carry, and what an empty
// row sends, which shows the keys it omits and the ones that go out as null. Zero goes through
// the view's constructor where it has one; otherwise it is the literal its sender builds.
type View struct {
	Full any `json:"full"`
	Zero any `json:"zero"`
}

// Check compares v, as indented JSON, with web/src/lib/api/contract/<name>.json. With
// UPDATE_CONTRACT=1 in the environment it writes the file instead.
func Check(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	got = append(got, '\n')
	path := filepath.Join(repoRoot(t), "web", "src", "lib", "api", "contract", name+".json")

	if os.Getenv("UPDATE_CONTRACT") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run make contract)", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf(
			"%s no longer matches what the daemon sends: run make contract and fix what the web check reports",
			path,
		)
	}
}

// repoRoot is the directory holding go.mod, found from the test's working directory.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// Full returns a T with every exported field set, pointers, slices and maps included, so its
// JSON carries every key T can send. Structs without exported fields, such as time.Time and
// the closed registries, keep their zero value; interfaces stay nil. It panics on a type nested
// deeper than it fills, rather than return one with keys missing.
func Full[T any]() T {
	var v T
	fill(reflect.ValueOf(&v).Elem(), 0)
	return v
}

var rawMessage = reflect.TypeFor[json.RawMessage]()

// fill sets v to a non-zero value of its kind. An embedded unexported struct is not settable
// itself, but its exported fields are, and JSON promotes them, so structs are walked regardless.
func fill(v reflect.Value, depth int) {
	if depth > 16 {
		panic(fmt.Sprintf("contracttest: %s nests deeper than Full fills", v.Type()))
	}
	if v.Kind() == reflect.Struct {
		for _, field := range v.Fields() {
			fill(field, depth+1)
		}
		return
	}
	if !v.CanSet() {
		return
	}
	//nolint:exhaustive // other kinds stay zero: an interface sends null, the rest never reach JSON
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1.5)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem(), depth+1)
	case reflect.Slice:
		if v.Type() == rawMessage {
			v.SetBytes([]byte("{}"))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), depth+1)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		key := reflect.New(v.Type().Key()).Elem()
		fill(key, depth+1)
		elem := reflect.New(v.Type().Elem()).Elem()
		fill(elem, depth+1)
		m.SetMapIndex(key, elem)
		v.Set(m)
	}
}
