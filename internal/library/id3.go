package library

import (
	"bufio"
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

// Header and frame flags used by readID3.
const (
	id3Unsynchronised  = 0x80
	id3ExtendedHeader  = 0x40
	frameGrouped       = 0x40
	frameCompressed    = 0x08
	frameEncrypted     = 0x04
	frameUnsynchronise = 0x02
	frameDataLength    = 0x01
)

func readID3(path string) (audioTags, error) {
	var tags audioTags
	file, err := os.Open(path)
	if err != nil {
		return tags, fmt.Errorf("open audio file: %w", err)
	}
	defer file.Close()

	// Tags read before an error are still returned.
	err = parseID3(file, &tags)
	if tags.Artist == "" {
		tags.Artist = tags.AlbumArtist
	}
	if tags.AlbumArtist == "" {
		tags.AlbumArtist = tags.Artist
	}
	return tags, err
}

func parseID3(file *os.File, tags *audioTags) error {
	var header [10]byte
	if _, err := io.ReadFull(file, header[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		return fmt.Errorf("read ID3 header: %w", err)
	}
	version := header[3]
	if string(header[:3]) != "ID3" || (version != 3 && version != 4) {
		return nil
	}
	tagSize, err := synchsafe(header[6:10])
	if err != nil {
		return fmt.Errorf("read ID3 tag size: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect audio file: %w", err)
	}
	if int64(10)+int64(tagSize) > info.Size() {
		return errors.New("ID3 tag extends beyond the audio file")
	}

	section := io.NewSectionReader(file, 10, int64(tagSize))
	var body tagBody = seekableBody{section}
	if version == 3 && header[5]&id3Unsynchronised != 0 {
		// Version 2.3 frame sizes do not count the added bytes, so the whole
		// tag must be decoded to find where each frame starts.
		body = streamedBody{&resynchronizer{source: bufio.NewReader(section)}}
	}

	if header[5]&id3ExtendedHeader != 0 {
		var sizeBytes [4]byte
		if _, err := io.ReadFull(body, sizeBytes[:]); err != nil {
			return fmt.Errorf("read ID3 extended header: %w", err)
		}
		size, err := frameSize(sizeBytes[:], version)
		if err != nil {
			return fmt.Errorf("read ID3 extended header size: %w", err)
		}
		skip := int64(size)
		if version == 4 {
			skip -= 4 // Version 2.4 counts the size field itself.
		}
		if skip < 0 || body.skip(skip) != nil {
			return errors.New("invalid ID3 extended header size")
		}
	}

	for {
		var frameHeader [10]byte
		if _, err := io.ReadFull(body, frameHeader[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return fmt.Errorf("read ID3 frame header: %w", err)
		}
		frameID := string(frameHeader[:4])
		if frameID == "\x00\x00\x00\x00" {
			return nil
		}
		size, err := frameSize(frameHeader[4:8], version)
		if err != nil {
			return fmt.Errorf("read ID3 frame %q size: %w", frameID, err)
		}
		if !isTextFrame(frameID) || !frameSizeIsReadable(size) {
			err = body.skip(int64(size))
		} else {
			data := make([]byte, size)
			if _, err = io.ReadFull(body, data); err == nil {
				if data, ok := frameContent(data, header, frameHeader); ok {
					tags.set(frameID, decodeTextFrame(data))
				}
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("ID3 frame %q extends beyond its tag", frameID)
		}
		if err != nil {
			return fmt.Errorf("read ID3 frame %q: %w", frameID, err)
		}
	}
}

func (t *audioTags) set(frameID, value string) {
	switch frameID {
	case "TIT2":
		t.Title = firstValue(t.Title, value)
	case "TPE1":
		t.Artist = firstValue(t.Artist, value)
	case "TPE2":
		t.AlbumArtist = firstValue(t.AlbumArtist, value)
	case "TALB":
		t.Album = firstValue(t.Album, value)
	case "TRCK":
		t.Track = firstTrack(t.Track, value)
	}
}

// frameContent removes any additions described by the frame's flags. It
// reports false for frames that cannot be read, such as compressed ones.
func frameContent(data []byte, tagHeader, frameHeader [10]byte) ([]byte, bool) {
	flags := frameHeader[9]
	if tagHeader[3] == 3 {
		return data, frameHeader[8] == 0 && flags == 0
	}
	if flags&(frameCompressed|frameEncrypted) != 0 {
		return nil, false
	}
	extra := 0
	if flags&frameGrouped != 0 {
		extra++
	}
	if flags&frameDataLength != 0 {
		extra += 4
	}
	if len(data) < extra {
		return nil, false
	}
	data = data[extra:]
	if flags&frameUnsynchronise != 0 || tagHeader[5]&id3Unsynchronised != 0 {
		data = bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
	}
	return data, true
}

// tagBody reads the part of a tag after its header. skip returns io.EOF if
// fewer than n bytes remain.
type tagBody interface {
	io.Reader
	skip(n int64) error
}

type seekableBody struct{ *io.SectionReader }

func (b seekableBody) skip(n int64) error {
	position, err := b.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if n > b.Size()-position {
		return io.EOF
	}
	_, err = b.Seek(n, io.SeekCurrent)
	return err
}

type streamedBody struct{ io.Reader }

func (b streamedBody) skip(n int64) error {
	_, err := io.CopyN(io.Discard, b.Reader, n)
	return err
}

// resynchronizer reverses ID3 unsynchronisation by dropping the zero byte that
// was added after each 0xFF.
type resynchronizer struct {
	source  *bufio.Reader
	afterFF bool
}

func (r *resynchronizer) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		b, err := r.source.ReadByte()
		if err != nil {
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if r.afterFF && b == 0 {
			r.afterFF = false
			continue
		}
		r.afterFF = b == 0xFF
		p[n] = b
		n++
	}
	return n, nil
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
