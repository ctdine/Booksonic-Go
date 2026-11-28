package library

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
)

const maxID3TextFrame = 1 << 20

type audioTags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Track       *int
}

func readID3(path string) (audioTags, error) {
	var tags audioTags
	file, err := os.Open(path)
	if err != nil {
		return tags, fmt.Errorf("open audio file: %w", err)
	}
	defer file.Close()

	var header [10]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return tags, nil
		}
		return tags, fmt.Errorf("read ID3 header: %w", err)
	}
	if string(header[:3]) != "ID3" || (header[3] != 3 && header[3] != 4) {
		return tags, nil
	}
	tagSize, err := synchsafe(header[6:10])
	if err != nil {
		return tags, fmt.Errorf("read ID3 tag size: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return tags, fmt.Errorf("inspect audio file: %w", err)
	}
	tagEnd := int64(10) + int64(tagSize)
	if tagEnd > info.Size() {
		return tags, errors.New("ID3 tag extends beyond the audio file")
	}

	offset := int64(10)
	if header[5]&0x40 != 0 {
		var extendedSizeBytes [4]byte
		if _, err := file.ReadAt(extendedSizeBytes[:], offset); err != nil {
			return tags, fmt.Errorf("read ID3 extended header: %w", err)
		}
		extendedSize, err := frameSize(extendedSizeBytes[:], header[3])
		if err != nil {
			return tags, fmt.Errorf("read ID3 extended header size: %w", err)
		}
		skip := int64(extendedSize)
		if header[3] == 3 {
			skip += 4
		}
		if skip < 4 || offset+skip > tagEnd {
			return tags, errors.New("invalid ID3 extended header size")
		}
		offset += skip
	}

	for offset+10 <= tagEnd {
		var frameHeader [10]byte
		if _, err := file.ReadAt(frameHeader[:], offset); err != nil {
			return tags, fmt.Errorf("read ID3 frame header: %w", err)
		}
		frameID := string(frameHeader[:4])
		if frameID == "\x00\x00\x00\x00" {
			break
		}
		size, err := frameSize(frameHeader[4:8], header[3])
		if err != nil {
			return tags, fmt.Errorf("read ID3 frame %q size: %w", frameID, err)
		}
		dataOffset := offset + 10
		if int64(size) > tagEnd-dataOffset {
			return tags, fmt.Errorf("ID3 frame %q extends beyond its tag", frameID)
		}
		if isTextFrame(frameID) && frameSizeIsReadable(size) && frameHeader[8] == 0 && frameHeader[9] == 0 {
			data := make([]byte, size)
			if _, err := file.ReadAt(data, dataOffset); err != nil {
				return tags, fmt.Errorf("read ID3 frame %q: %w", frameID, err)
			}
			value := decodeTextFrame(data)
			switch frameID {
			case "TIT2":
				tags.Title = firstValue(tags.Title, value)
			case "TPE1":
				tags.Artist = firstValue(tags.Artist, value)
			case "TPE2":
				tags.AlbumArtist = firstValue(tags.AlbumArtist, value)
			case "TALB":
				tags.Album = firstValue(tags.Album, value)
			case "TRCK":
				tags.Track = firstTrack(tags.Track, value)
			}
		}
		offset = dataOffset + int64(size)
	}

	if tags.Artist == "" {
		tags.Artist = tags.AlbumArtist
	}
	if tags.AlbumArtist == "" {
		tags.AlbumArtist = tags.Artist
	}
	return tags, nil
}

func synchsafe(value []byte) (uint32, error) {
	if len(value) != 4 {
		return 0, errors.New("expected four bytes")
	}
	for _, b := range value {
		if b&0x80 != 0 {
			return 0, errors.New("high bit set in synchsafe integer")
		}
	}
	return uint32(value[0])<<21 | uint32(value[1])<<14 | uint32(value[2])<<7 | uint32(value[3]), nil
}

func frameSize(value []byte, version byte) (uint32, error) {
	if len(value) != 4 {
		return 0, errors.New("expected four bytes")
	}
	if version == 4 {
		return synchsafe(value)
	}
	return binary.BigEndian.Uint32(value), nil
}

func isTextFrame(frameID string) bool {
	switch frameID {
	case "TIT2", "TPE1", "TPE2", "TALB", "TRCK":
		return true
	default:
		return false
	}
}

func frameSizeIsReadable(size uint32) bool {
	return size > 1 && size <= maxID3TextFrame
}

func decodeTextFrame(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	encoding := data[0]
	content := data[1:]
	var value string
	switch encoding {
	case 0:
		value = decodeLatin1(content)
	case 1:
		value = decodeUTF16(content, true)
	case 2:
		value = decodeUTF16(content, false)
	case 3:
		value = strings.ToValidUTF8(string(beforeNull(content)), "\uFFFD")
	default:
		return ""
	}
	return strings.TrimSpace(value)
}

func decodeLatin1(value []byte) string {
	value = beforeNull(value)
	runes := make([]rune, len(value))
	for i, b := range value {
		runes[i] = rune(b)
	}
	return strings.TrimSpace(string(runes))
}

func decodeUTF16(value []byte, hasBOM bool) string {
	littleEndian := false
	if hasBOM && len(value) >= 2 {
		switch {
		case value[0] == 0xFF && value[1] == 0xFE:
			littleEndian = true
			value = value[2:]
		case value[0] == 0xFE && value[1] == 0xFF:
			value = value[2:]
		}
	}
	units := make([]uint16, 0, len(value)/2)
	for len(value) >= 2 {
		var unit uint16
		if littleEndian {
			unit = binary.LittleEndian.Uint16(value[:2])
		} else {
			unit = binary.BigEndian.Uint16(value[:2])
		}
		if unit == 0 {
			break
		}
		units = append(units, unit)
		value = value[2:]
	}
	return strings.TrimSpace(string(utf16.Decode(units)))
}

func beforeNull(value []byte) []byte {
	if index := bytes.IndexByte(value, 0); index >= 0 {
		return value[:index]
	}
	return value
}

func firstValue(existing, value string) string {
	if existing != "" {
		return existing
	}
	return value
}

func firstTrack(existing *int, value string) *int {
	if existing != nil {
		return existing
	}
	parts := strings.SplitN(value, "/", 2)
	number, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || number <= 0 {
		return nil
	}
	return &number
}
