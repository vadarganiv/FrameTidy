package metadata

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJPEGDateTimeOriginal(t *testing.T) {
	for _, test := range []struct {
		name  string
		order binary.ByteOrder
	}{
		{"little endian", binary.LittleEndian},
		{"big endian", binary.BigEndian},
	} {
		t.Run(test.name, func(t *testing.T) {
			photo := testJPEG(t, testEXIF(test.order, "2026:12:02 13:11:10"))
			date, err := readJPEGDate(bytes.NewReader(photo))
			if err != nil {
				t.Fatal(err)
			}
			if date.Time.Format(time.DateOnly) != "2026-12-02" || date.Source != "exif.DateTimeOriginal" {
				t.Errorf("unexpected date %+v", date)
			}
		})
	}
}

func TestJPEGUnknownAndBrokenMetadata(t *testing.T) {
	invalidOffset := testEXIF(binary.BigEndian, "2026:12:02 13:11:10")
	binary.BigEndian.PutUint32(invalidOffset[36:40], 0xffffffff)
	for _, test := range []struct {
		name string
		jpeg []byte
		fail bool
	}{
		{"no EXIF", testJPEG(t, nil), false},
		{"invalid date", testJPEG(t, testEXIF(binary.LittleEndian, "2026:02:31 00:00:00")), false},
		{"invalid EXIF offset", testJPEG(t, invalidOffset), true},
		{"broken JPEG", []byte("not a JPEG"), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			date, err := readJPEGDate(bytes.NewReader(test.jpeg))
			if (err != nil) != test.fail || !date.Time.IsZero() {
				t.Errorf("date = %+v, error = %v, want no date, fail = %t", date, err, test.fail)
			}
		})
	}
}

func TestMissingFFprobeDoesNotPreventReadingJPEG(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "фото с датой.JPG")
	if err := os.WriteFile(filename, testJPEG(t, nil), 0600); err != nil {
		t.Fatal(err)
	}
	reader := NewReader(filepath.Join(dir, "missing.exe"))
	if _, err := reader.Read(context.Background(), filename, Photo); err != nil {
		t.Errorf("unexpected JPEG error: %v", err)
	}
	if _, err := reader.Read(context.Background(), filepath.Join(dir, "clip.mp4"), Video); err == nil {
		t.Error("expected missing ffprobe error for video")
	}
}

func testJPEG(t *testing.T, tiff []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	if tiff == nil {
		return buf.Bytes()
	}
	photo := []byte{0xff, 0xd8, 0xff, 0xe1}
	photo = binary.BigEndian.AppendUint16(photo, uint16(len(tiff)+8))
	photo = append(photo, "Exif\x00\x00"...)
	photo = append(photo, tiff...)
	return append(photo, buf.Bytes()[2:]...)
}

func testEXIF(order binary.ByteOrder, stamp string) []byte {
	// TIFF header, IFD0 with an ExifIFDPointer, then one EXIF entry.
	data := make([]byte, 44)
	copy(data, "II")
	if order == binary.BigEndian {
		copy(data, "MM")
	}
	order.PutUint16(data[2:4], 42)
	order.PutUint32(data[4:8], 8)
	order.PutUint16(data[8:10], 1)
	order.PutUint16(data[10:12], 0x8769)
	order.PutUint16(data[12:14], 4)
	order.PutUint32(data[14:18], 1)
	order.PutUint32(data[18:22], 26)
	order.PutUint16(data[26:28], 1)
	order.PutUint16(data[28:30], 0x9003)
	order.PutUint16(data[30:32], 2)
	order.PutUint32(data[32:36], uint32(len(stamp)+1))
	order.PutUint32(data[36:40], 44)
	return append(append(data, stamp...), 0)
}
