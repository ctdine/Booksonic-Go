package library

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

type testFrame struct {
	id    string
	flags byte
	data  []byte
}

func unsynchronise(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{0xFF}, []byte{0xFF, 0x00})
}

func text(value string) []byte { return append([]byte{3}, value...) }

func buildTag(version, flags byte, prefix []byte, frames ...testFrame) []byte {
	body := append([]byte(nil), prefix...)
	for _, frame := range frames {
		header := make([]byte, 10)
		copy(header, frame.id)
		if version == 4 {
			putSynchsafe(header[4:8], uint32(len(frame.data)))
		} else {
			binary.BigEndian.PutUint32(header[4:8], uint32(len(frame.data)))
		}
		header[9] = frame.flags
		body = append(append(body, header...), frame.data...)
	}
	if version == 3 && flags&0x80 != 0 {
		body = unsynchronise(body)
	}
	header := []byte{'I', 'D', '3', version, 0, flags, 0, 0, 0, 0}
	putSynchsafe(header[6:], uint32(len(body)))
	return append(header, body...)
}

func readTestTag(t *testing.T, data []byte) (audioTags, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chapter.mp3")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return readID3(path)
}

func TestReadID3Unsynchronised(t *testing.T) {
	// FF 00 in the artwork is stored as FF 00 00; only one zero was added.
	artwork := bytes.Repeat([]byte{0xFF, 0x00, 0xFF, 0xE0, 0xFF, 0xFF, 1}, 9000)
	utf16Title := []byte{1, 0xFF, 0xFE, 'O', 0, 'n', 0, 'e', 0}
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"2.3 artwork before text", buildTag(3, 0x80, nil,
			testFrame{"APIC", 0, artwork}, testFrame{"TIT2", 0, utf16Title}, testFrame{"TRCK", 0, text("7")})},
		{"2.3 extended header", buildTag(3, 0xC0, []byte{0, 0, 0, 6, 0, 0, 0, 0, 0, 0},
			testFrame{"APIC", 0, artwork}, testFrame{"TIT2", 0, utf16Title}, testFrame{"TRCK", 0, text("7")})},
		{"2.3 without the flag", buildTag(3, 0, nil,
			testFrame{"APIC", 0, artwork}, testFrame{"TIT2", 0, utf16Title}, testFrame{"TRCK", 0, text("7")})},
		{"2.4 flags on each frame", buildTag(4, 0, nil,
			testFrame{"APIC", 0x02, unsynchronise(artwork)},
			testFrame{"TIT2", 0x03, append([]byte{0, 0, 0, 9}, unsynchronise(utf16Title)...)},
			testFrame{"TRCK", 0x40, append([]byte{1}, text("7")...)})},
		{"2.4 flag on the tag", buildTag(4, 0x80, nil,
			testFrame{"APIC", 0x02, unsynchronise(artwork)},
			testFrame{"TIT2", 0, unsynchronise(utf16Title)}, testFrame{"TRCK", 0, text("7")})},
		{"2.4 extended header without the flag", buildTag(4, 0x40, []byte{0, 0, 0, 6, 1, 0},
			testFrame{"APIC", 0, artwork}, testFrame{"TIT2", 0, utf16Title}, testFrame{"TRCK", 0, text("7")})},
	} {
		t.Run(test.name, func(t *testing.T) {
			tags, err := readTestTag(t, test.data)
			if err != nil || tags.Title != "One" || tags.Track == nil || *tags.Track != 7 {
				t.Fatalf("got %+v, %v", tags, err)
			}
		})
	}
}

func TestReadID3KeepsTagsBeforeBadFrame(t *testing.T) {
	for _, flags := range []byte{0, 0x80} {
		data := buildTag(3, flags, nil, testFrame{"TIT2", 0, text("One")}, testFrame{"TPE2", 0, text("Reader")},
			testFrame{"APIC", 0, []byte{1, 2, 3}})
		data[len(data)-9] = 0x7F // Enlarge the last frame far beyond the tag.
		tags, err := readTestTag(t, data)
		if err == nil || tags.Title != "One" || tags.Artist != "Reader" {
			t.Errorf("flags %#x: got %+v, %v", flags, tags, err)
		}
	}
}

func TestReadID3SkipsUnreadableFrames(t *testing.T) {
	tags, err := readTestTag(t, buildTag(4, 0, nil,
		testFrame{"TIT2", 0x08, text("compressed")}, testFrame{"TIT2", 0x04, text("encrypted")},
		testFrame{"TALB", 0x01, []byte{0, 0}}, testFrame{"TPE1", 0, text("Reader")}))
	if err != nil || tags.Title != "" || tags.Album != "" || tags.Artist != "Reader" {
		t.Fatalf("got %+v, %v", tags, err)
	}
}

func FuzzReadID3(f *testing.F) {
	f.Add(buildTag(3, 0xC0, []byte{0, 0, 0, 6, 0, 0, 0, 0, 0, 0}, testFrame{"TIT2", 0, text("One")}))
	f.Add(buildTag(4, 0x80, nil, testFrame{"TIT2", 0x43, text("One two three")}))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = readTestTag(t, data)
	})
}
