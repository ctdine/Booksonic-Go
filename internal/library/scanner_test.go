package library

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memoryRepository struct {
	items []Item
}

func cleanupScanner(t *testing.T, scanner *Scanner) {
	t.Helper()
	t.Cleanup(func() {
		if err := scanner.Close(); err != nil {
			t.Errorf("close scanner: %v", err)
		}
	})
}

func (r *memoryRepository) SaveScan(_ context.Context, _ string, items []Item) (int64, error) {
	r.items = append([]Item(nil), items...)
	return 1, nil
}

func (r *memoryRepository) LibraryStatistics(_ context.Context, root string) (Statistics, error) {
	var stats Statistics
	for _, item := range r.items {
		if item.Library != root {
			continue
		}
		if item.IsRoot {
			stats.Scanned = true
		}
		if item.IsDir && !item.IsRoot && item.ParentPath == root {
			stats.Authors++
		}
		if item.IsAlbum {
			stats.BookFolders++
		}
		if !item.IsDir {
			stats.AudioFiles++
		}
	}
	return stats, nil
}

func (*memoryRepository) Libraries(context.Context) ([]Item, error) { return nil, nil }
func (r *memoryRepository) ItemByID(_ context.Context, id int64) (Item, error) {
	for _, item := range r.items {
		if item.ID == id {
			return item, nil
		}
	}
	return Item{}, ErrItemNotFound
}

func (*memoryRepository) Children(context.Context, int64) ([]Item, error) { return nil, nil }

func (*memoryRepository) SearchArtists(context.Context, int64, string, int, int) ([]Item, error) {
	return nil, nil
}

func (*memoryRepository) SearchAlbums(context.Context, int64, string, int, int) ([]Item, error) {
	return nil, nil
}

func (*memoryRepository) SearchSongs(context.Context, int64, string, int, int) ([]Item, error) {
	return nil, nil
}

func (*memoryRepository) Books(context.Context, string, string, int64, int) ([]Item, error) {
	return nil, nil
}
func (*memoryRepository) HasSelectedCover(context.Context, string, string) (bool, error) {
	return false, nil
}
func (*memoryRepository) SelectedCover(context.Context, string, string) (SelectedCover, error) {
	return SelectedCover{}, ErrCoverArtNotFound
}
func (*memoryRepository) SaveSelectedCover(context.Context, string, string, SelectedCover) error {
	return nil
}
func (*memoryRepository) DeleteSelectedCover(context.Context, string, string) error { return nil }

func TestRelativePathRejectsOutsideLibrary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	scanner, err := NewScanner(root, &memoryRepository{}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	for _, path := range []string{
		filepath.Join(root, "..", "outside.mp3"),
		filepath.Join(root+"-other", "outside.mp3"),
	} {
		if relative, err := scanner.RelativePath(Item{Path: path}); err == nil {
			t.Errorf("outside path returned %q without an error", relative)
		}
	}
}

func TestScanReadsTaggedAudioAndSkipsOutsideSymlinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "library")
	book := filepath.Join(root, "Alex Example", "The Quiet Voyage")
	if err := os.MkdirAll(book, 0700); err != nil {
		t.Fatal(err)
	}
	chapter := filepath.Join(book, "01 - Chapter 1.mp3")
	if err := os.WriteFile(chapter, testID3(4, map[string]string{
		"TIT2": "Chapter 1",
		"TPE1": "Alex Example",
		"TALB": "The Quiet Voyage",
		"TRCK": "1/3",
	}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "cover.jpg"), []byte("not audio"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("not audio"), 0600); err != nil {
		t.Fatal(err)
	}
	hiddenBook := filepath.Join(root, ".hidden", "Hidden Book")
	if err := os.MkdirAll(hiddenBook, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hiddenBook, "secret.mp3"), testID3(4, map[string]string{"TIT2": "Hidden"}), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.mp3")
	if err := os.WriteFile(outside, testID3(4, map[string]string{"TIT2": "Outside"}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(book, "outside.mp3")); err != nil {
		t.Fatal(err)
	}

	repository := &memoryRepository{}
	scanner, err := NewScanner(root, repository, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	if err := scanner.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}

	wantPaths := map[string]bool{
		root:                                true,
		filepath.Join(root, "Alex Example"): true,
		book:                                true,
		chapter:                             true,
	}
	itemsByPath := make(map[string]Item, len(repository.items))
	for _, item := range repository.items {
		itemsByPath[item.Path] = item
		relative, err := filepath.Rel(root, item.Path)
		if err != nil {
			t.Fatal(err)
		}
		if relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			t.Fatalf("scanner saved path outside library root: %q", item.Path)
		}
	}
	if len(itemsByPath) != len(wantPaths) {
		t.Fatalf("scanned %d entries, want %d: %+v", len(itemsByPath), len(wantPaths), itemsByPath)
	}
	for path := range wantPaths {
		if _, ok := itemsByPath[path]; !ok {
			t.Errorf("missing scanned path %q", path)
		}
	}
	scannedChapter := itemsByPath[chapter]
	if scannedChapter.Title != "Chapter 1" || scannedChapter.Artist != "Alex Example" || scannedChapter.Album != "The Quiet Voyage" {
		t.Fatalf("unexpected chapter metadata: %+v", scannedChapter)
	}
	if scannedChapter.Track == nil || *scannedChapter.Track != 1 {
		t.Fatalf("chapter track = %v, want 1", scannedChapter.Track)
	}
	if !itemsByPath[book].IsAlbum || itemsByPath[filepath.Join(root, "Alex Example")].IsAlbum {
		t.Fatal("album detection did not distinguish book folders from authors")
	}
	if itemsByPath[book].Album != "The Quiet Voyage" || itemsByPath[book].Artist != "Alex Example" {
		t.Fatalf("book folder did not retain its tagged search fields: %+v", itemsByPath[book])
	}
	author := itemsByPath[filepath.Join(root, "Alex Example")]
	if author.Artist != "Alex Example" {
		t.Fatalf("author folder did not retain its tagged artist: %+v", author)
	}
}

func TestScanLogsAudioErrorsWithoutAbsoluteLibraryPaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private-library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	chapter := filepath.Join(root, "broken.mp3")
	if err := os.WriteFile(chapter, []byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 16}, 0600); err != nil {
		t.Fatal(err)
	}

	var logOutput strings.Builder
	scanner, err := NewScanner(root, &memoryRepository{}, log.New(&logOutput, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	if err := scanner.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logOutput.String(), "read audio tags") {
		t.Fatalf("scan log does not include the expected diagnostic: %q", logOutput.String())
	}
	if strings.Contains(logOutput.String(), root) {
		t.Fatalf("scan log exposed the absolute library path: %q", logOutput.String())
	}
}

func TestScannerRequiresExistingDirectory(t *testing.T) {
	repository := &memoryRepository{}
	if _, err := NewScanner(filepath.Join(t.TempDir(), "missing"), repository, nil); err == nil {
		t.Fatal("scanner accepted a missing library folder")
	}
}

func TestCoverArtSkipsSymlinksOutsideLibrary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "library")
	book := filepath.Join(root, "author", "book")
	if err := os.MkdirAll(book, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.jpg")
	if err := os.WriteFile(outside, []byte("outside image"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(book, "cover.jpg")); err != nil {
		t.Fatal(err)
	}
	repository := &memoryRepository{items: []Item{{ID: 1, Path: book, IsDir: true}}}
	scanner, err := NewScanner(root, repository, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	file, _, err := scanner.OpenCoverArt(context.Background(), 1)
	if file != nil {
		_ = file.Close()
		t.Fatal("cover-art lookup followed a symlink outside the library")
	}
	if !errors.Is(err, ErrCoverArtNotFound) {
		t.Fatalf("cover-art lookup returned %v, want ErrCoverArtNotFound", err)
	}
}

func TestOpenAudioFileValidatesPathBeforeOpening(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "library")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "chapter.mp3")
	if err := os.WriteFile(inside, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.mp3")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked.mp3")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	repository := &memoryRepository{items: []Item{
		{ID: 1, Path: inside, Name: "chapter.mp3"},
		{ID: 2, Path: link, Name: "linked.mp3"},
	}}
	scanner, err := NewScanner(root, repository, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)

	file, item, err := scanner.OpenAudioFile(context.Background(), 1)
	if err != nil {
		t.Fatalf("open chapter inside library: %v", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Errorf("close chapter: %v", err)
		}
	}()
	if item.ID != 1 {
		t.Fatalf("opened item ID = %d, want 1", item.ID)
	}
	content, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "inside" {
		t.Fatalf("opened content = %q, want inside", content)
	}

	outsideFile, _, err := scanner.OpenAudioFile(context.Background(), 2)
	if outsideFile != nil {
		_ = outsideFile.Close()
		t.Fatal("opened an audio file through a symlink outside the library")
	}
	if err == nil {
		t.Fatal("outside symlink returned no error")
	}
}

func TestOpenAudioFileCannotRacePathOutsideLibrary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(root, "chapter.mp3")
	if err := os.WriteFile(audioPath, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(base, "outside.mp3")
	if err := os.WriteFile(outsidePath, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	alternatePath := filepath.Join(root, "alternate.mp3")
	if err := os.Symlink(outsidePath, alternatePath); err != nil {
		t.Fatal(err)
	}
	repository := &memoryRepository{items: []Item{{ID: 1, Path: audioPath, Name: "chapter.mp3"}}}
	scanner, err := NewScanner(root, repository, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)

	stop := make(chan struct{})
	done := make(chan struct{})
	swapErrors := make(chan error, 1)
	defer func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-done
	}()
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := os.Rename(alternatePath, audioPath); err != nil {
				swapErrors <- err
				return
			}
			if err := os.WriteFile(alternatePath, []byte("inside"), 0600); err != nil {
				swapErrors <- err
				return
			}
			if err := os.Rename(alternatePath, audioPath); err != nil {
				swapErrors <- err
				return
			}
			if err := os.Symlink(outsidePath, alternatePath); err != nil {
				swapErrors <- err
				return
			}
		}
	}()

	for range 50000 {
		file, _, err := scanner.OpenAudioFile(context.Background(), 1)
		if err != nil {
			continue
		}
		content, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if string(content) == "outside" {
			close(stop)
			t.Fatal("opened an outside file after a concurrent path swap")
		}
	}
	close(stop)
	<-done
	select {
	case err := <-swapErrors:
		t.Fatalf("swap library path: %v", err)
	default:
	}
}

func TestScanHonorsCancelledContext(t *testing.T) {
	root := t.TempDir()
	repository := &memoryRepository{}
	scanner, err := NewScanner(root, repository, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanupScanner(t, scanner)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := scanner.Scan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan returned %v", err)
	}
	if len(repository.items) != 0 {
		t.Fatalf("cancelled scan saved %d items", len(repository.items))
	}
}

func TestIndexGroup(t *testing.T) {
	for input, want := range map[string]string{
		"Alex Example": "A",
		"  Beyoncé":    "B",
		"123 Authors":  "#",
		"":             "#",
	} {
		if got := IndexGroup(input); got != want {
			t.Errorf("IndexGroup(%q) = %q, want %q", input, got, want)
		}
	}
}
