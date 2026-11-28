package library

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestReadID3TextFrames(t *testing.T) {
	for _, version := range []byte{3, 4} {
		t.Run(string(rune('0'+version)), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "chapter.mp3")
			data := testID3(version, map[string]string{
				"TIT2": "Chapter 1",
				"TPE1": "Alex Example",
				"TPE2": "Book Narrator",
				"TALB": "The Quiet Voyage",
				"TRCK": "1/3",
			})
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			tags, err := readID3(path)
			if err != nil {
				t.Fatal(err)
			}
			if tags.Title != "Chapter 1" || tags.Artist != "Alex Example" || tags.AlbumArtist != "Book Narrator" || tags.Album != "The Quiet Voyage" {
				t.Fatalf("unexpected text tags: %+v", tags)
			}
			if tags.Track == nil || *tags.Track != 1 {
				t.Fatalf("track = %v, want 1", tags.Track)
			}
		})
	}
}

func TestReadID3MalformedTagIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.mp3")
	if err := os.WriteFile(path, []byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 100}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readID3(path); err == nil {
		t.Fatal("malformed ID3 size was accepted")
	}
}

func testID3(version byte, values map[string]string) []byte {
	var frames []byte
	for _, frameID := range []string{"TIT2", "TPE1", "TPE2", "TALB", "TRCK"} {
		value, ok := values[frameID]
		if !ok {
			continue
		}
		frame := append([]byte{3}, []byte(value)...)
		frame = append(frame, 0)
		header := make([]byte, 10)
		copy(header[:4], frameID)
		if version == 4 {
			putSynchsafe(header[4:8], uint32(len(frame)))
		} else {
			binary.BigEndian.PutUint32(header[4:8], uint32(len(frame)))
		}
		frames = append(frames, header...)
		frames = append(frames, frame...)
	}
	header := []byte{'I', 'D', '3', version, 0, 0, 0, 0, 0, 0}
	putSynchsafe(header[6:10], uint32(len(frames)))
	return append(header, frames...)
}

func putSynchsafe(target []byte, value uint32) {
	target[0] = byte(value >> 21 & 0x7f)
	target[1] = byte(value >> 14 & 0x7f)
	target[2] = byte(value >> 7 & 0x7f)
	target[3] = byte(value & 0x7f)
}
