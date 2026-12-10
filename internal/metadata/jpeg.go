package metadata

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

func readJPEGDate(input io.Reader) (Date, error) {
	r := bufio.NewReader(input)
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Date{}, err
	}
	if header != [2]byte{0xff, 0xd8} {
		return Date{}, errors.New("missing JPEG start-of-image marker")
	}

	var date Date
	var exifErr error
	var sawFrame bool
	for {
		marker, err := jpegMarker(r)
		if err != nil {
			return Date{}, err
		}
		switch {
		case marker == 0xd9:
			return Date{}, errors.New("JPEG ends before the first scan")
		case marker == 0x01: // TEM has no segment payload.
			continue
		case marker < 0xc0 || (marker >= 0xd0 && marker <= 0xd8):
			return Date{}, fmt.Errorf("unexpected JPEG marker 0x%02x", marker)
		}
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return Date{}, err
		}
		length := int(binary.BigEndian.Uint16(header[:])) - len(header)
		if length < 0 {
			return Date{}, errors.New("invalid JPEG segment length")
		}
		if marker == 0xe1 && date.Time.IsZero() {
			payload := make([]byte, length)
			if _, err := io.ReadFull(r, payload); err != nil {
				return Date{}, err
			}
			if tiff, ok := bytes.CutPrefix(payload, []byte("Exif\x00\x00")); ok {
				var err error
				date, err = exifOriginalDate(tiff)
				if err != nil {
					exifErr = err
				} else if !date.Time.IsZero() {
					exifErr = nil
				}
			}
			continue
		}
		if _, err := r.Discard(length); err != nil {
			return Date{}, err
		}
		// The SOF family excludes DHT (C4), JPG (C8), and DAC (CC).
		if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			sawFrame = true
		}
		if marker == 0xda {
			if !sawFrame {
				return Date{}, errors.New("JPEG scan has no frame header")
			}
			return date, exifErr
		}
	}
}

func jpegMarker(r *bufio.Reader) (byte, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	if prefix != 0xff {
		return 0, errors.New("missing JPEG marker prefix")
	}
	for {
		marker, err := r.ReadByte()
		if err != nil || marker != 0xff {
			return marker, err
		}
	}
}

const (
	exifSubIFDTag     = 0x8769
	exifDateOriginal  = 0x9003
	tiffIFDEntryBytes = 12
)

type exifTIFF struct {
	data  []byte
	order binary.ByteOrder
}

func exifOriginalDate(data []byte) (Date, error) {
	if len(data) < 8 {
		return Date{}, errors.New("truncated EXIF TIFF header")
	}
	tiff := exifTIFF{data: data}
	switch string(data[:2]) {
	case "II":
		tiff.order = binary.LittleEndian
	case "MM":
		tiff.order = binary.BigEndian
	default:
		return Date{}, errors.New("invalid EXIF byte order")
	}
	if tiff.order.Uint16(data[2:4]) != 42 {
		return Date{}, errors.New("invalid EXIF TIFF header")
	}

	ifd, err := tiff.readIFD(tiff.order.Uint32(data[4:8]))
	if err != nil {
		return Date{}, err
	}
	exif := tiff.findTag(ifd, exifSubIFDTag)
	if exif == nil {
		return Date{}, nil
	}
	if tiff.order.Uint16(exif[2:4]) != 4 || tiff.order.Uint32(exif[4:8]) != 1 {
		return Date{}, errors.New("invalid EXIF sub-IFD pointer")
	}
	ifd, err = tiff.readIFD(tiff.order.Uint32(exif[8:12]))
	if err != nil {
		return Date{}, err
	}
	entry := tiff.findTag(ifd, exifDateOriginal)
	if entry == nil {
		return Date{}, nil
	}

	value, err := tiff.readASCII(entry)
	if err != nil {
		return Date{}, err
	}
	stamp, err := time.Parse("2006:01:02 15:04:05", value)
	if err != nil || stamp.Year() < 1 {
		return Date{}, nil
	}
	return Date{Time: stamp, Source: "exif.DateTimeOriginal"}, nil
}

func (t exifTIFF) readIFD(offset uint32) ([]byte, error) {
	if offset < 8 || uint64(offset)+2 > uint64(len(t.data)) {
		return nil, errors.New("EXIF IFD offset is out of bounds")
	}
	start := int(offset) + 2
	count := int(t.order.Uint16(t.data[int(offset):start]))
	end := start + count*tiffIFDEntryBytes
	if end+4 > len(t.data) {
		return nil, errors.New("truncated EXIF IFD")
	}
	return t.data[start:end], nil
}

func (t exifTIFF) findTag(entries []byte, tag uint16) []byte {
	for offset := 0; offset < len(entries); offset += tiffIFDEntryBytes {
		entry := entries[offset : offset+tiffIFDEntryBytes]
		if t.order.Uint16(entry[:2]) == tag {
			return entry
		}
	}
	return nil
}

func (t exifTIFF) readASCII(entry []byte) (string, error) {
	if t.order.Uint16(entry[2:4]) != 2 {
		return "", errors.New("EXIF DateTimeOriginal is not ASCII")
	}
	count := t.order.Uint32(entry[4:8])
	value := entry[8:12]
	if count > uint32(len(value)) {
		offset := t.order.Uint32(value)
		end := uint64(offset) + uint64(count)
		if offset < 8 || end > uint64(len(t.data)) {
			return "", errors.New("EXIF DateTimeOriginal is out of bounds")
		}
		value = t.data[offset:end]
	} else {
		value = value[:count]
	}
	return strings.TrimSpace(strings.TrimRight(string(value), "\x00")), nil
}
