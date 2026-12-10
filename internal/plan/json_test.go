package plan

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveJSONWritesUnicodeToNewUTF8File(t *testing.T) {
	p := newCopyPlan(t)
	addPlannedCopy(t, &p, "Съёмка 🎞.jpg", "2026/12/photos/Съёмка 🎞.jpg", "fixture")
	path := filepath.Join(filepath.Dir(p.Source), "План.json")
	if err := SaveJSON(context.Background(), p, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("{")) || !bytes.Contains(data, []byte("Съёмка 🎞.jpg")) {
		t.Fatalf("JSON does not contain the original UTF-8 path: %q", data)
	}
	got, err := ReadPlan(bytes.NewReader(data))
	if err != nil || !reflect.DeepEqual(got, p) {
		t.Fatalf("plan round trip = %+v, error %v", got, err)
	}
	p.Entries[0].Reason = "a different plan"
	if err := SaveJSON(context.Background(), p, path); !errors.Is(err, os.ErrExist) {
		t.Errorf("saving over an existing plan = %v, want os.ErrExist", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, after) {
		t.Errorf("existing plan changed: %v", err)
	}
}

func TestSaveJSONKeepsSourceReadOnly(t *testing.T) {
	p := newCopyPlan(t)
	addPlannedCopy(t, &p, "Фото.jpg", "photos/Фото.jpg", "fixture")
	output := filepath.Join(p.Source, "plan.json")
	if err := SaveJSON(context.Background(), p, output); err == nil {
		t.Fatal("saved a plan inside the source")
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected plan output inside source: %v", err)
	}
}

func TestReadPlanReportsUTF16Encoding(t *testing.T) {
	for _, value := range []string{"\xff\xfe{\x00}\x00", "\xfe\xff\x00{\x00}"} {
		if _, err := ReadPlan(strings.NewReader(value)); err == nil || !strings.Contains(err.Error(), "--out") {
			t.Errorf("UTF-16 plan error = %v, want direct save guidance", err)
		}
	}
}
