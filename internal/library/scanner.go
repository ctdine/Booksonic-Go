package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

var ErrScanInProgress = errors.New("library scan is already running")

type Status struct {
	Scanning bool
	Count    int
	Error    string
	// Refused is set when the last scan was not saved because too many known
	// audio files were missing.
	Refused bool
}

type Scanner struct {
	root       string
	rootFS     *os.Root
	repository Repository
	logger     *log.Logger
	mu         sync.RWMutex
	status     Status
}

func NewScanner(root string, repository Repository, logger *log.Logger) (*Scanner, error) {
	if strings.TrimSpace(root) == "" || repository == nil {
		return nil, errors.New("library folder and repository are required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve library folder: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("resolve library folder links: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("inspect library folder: %w", err)
	}
	if !info.IsDir() {
		return nil, errors.New("library path is not a directory")
	}
	rootFS, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fmt.Errorf("open library folder: %w", err)
	}
	openedRootInfo, err := rootFS.Stat(".")
	if err != nil {
		_ = rootFS.Close()
		return nil, fmt.Errorf("inspect opened library folder: %w", err)
	}
	if !os.SameFile(info, openedRootInfo) {
		_ = rootFS.Close()
		return nil, errors.New("library folder changed while it was being opened")
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Scanner{root: resolved, rootFS: rootFS, repository: repository, logger: logger}, nil
}

func (s *Scanner) Close() error {
	if err := s.rootFS.Close(); err != nil {
		return fmt.Errorf("close library folder: %w", err)
	}
	return nil
}

// Start begins a scan in the background. The scan is not saved if too many
// known audio files are missing. It does nothing if a scan is already running.
func (s *Scanner) Start() error {
	if err := s.start(false); err != nil && !errors.Is(err, ErrScanInProgress) {
		return err
	}
	return nil
}

// StartAllowingRemovals begins one scan that is saved however many audio files
// are missing. It returns ErrScanInProgress if a scan is already running.
func (s *Scanner) StartAllowingRemovals() error {
	return s.start(true)
}

func (s *Scanner) start(allowRemovals bool) error {
	s.mu.Lock()
	if s.status.Scanning {
		s.mu.Unlock()
		return ErrScanInProgress
	}
	s.status = Status{Scanning: true}
	s.mu.Unlock()

	go func() {
		err := s.scan(context.Background(), allowRemovals)
		s.mu.Lock()
		s.status.Scanning = false
		if err != nil {
			s.status.Error = "Library scan failed; check the server logs."
			var missing *MissingFilesError
			if errors.As(err, &missing) {
				s.status.Refused = true
				s.status.Error = fmt.Sprintf("Scan not saved: %d of %d known audio files are missing. "+
					"The library and bookmarks were not changed. Check that the audiobook folder is connected, then scan again.",
					missing.Missing, missing.Known)
			}
			s.logger.Printf("scan library: %s", s.redactLibraryPath(err.Error()))
		}
		s.mu.Unlock()
	}()
	return nil
}

func (s *Scanner) Scan(ctx context.Context) error {
	return s.scan(ctx, false)
}

func (s *Scanner) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Scanner) Statistics(ctx context.Context) (Statistics, error) {
	return s.repository.LibraryStatistics(ctx, s.root)
}

// UnreadableFiles returns the library-relative paths of up to limit audio
// files that the last saved scan could not read.
func (s *Scanner) UnreadableFiles(ctx context.Context, limit int) ([]string, error) {
	repository, ok := s.repository.(UnreadableRepository)
	if !ok {
		return nil, nil
	}
	items, err := repository.UnreadableFiles(ctx, s.root, limit)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(items))
	for _, item := range items {
		path, err := s.RelativePath(item)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func (s *Scanner) Libraries(ctx context.Context) ([]Item, error) {
	return s.repository.Libraries(ctx)
}

func (s *Scanner) ItemByID(ctx context.Context, id int64) (Item, error) {
	return s.repository.ItemByID(ctx, id)
}

func (s *Scanner) RelativePath(item Item) (string, error) {
	relative, err := s.relativePath(item.Path, false)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(relative), nil
}

func (s *Scanner) relativePath(path string, allowRoot bool) (string, error) {
	relative, err := filepath.Rel(s.root, path)
	if err != nil {
		return "", fmt.Errorf("make library path relative: %w", err)
	}
	if relative == "." && allowRoot {
		return relative, nil
	}
	if relative == "." || filepath.IsAbs(relative) || !filepath.IsLocal(relative) {
		return "", errors.New("path is outside the library folder")
	}
	return relative, nil
}

func (s *Scanner) OpenAudioFile(ctx context.Context, id int64) (*os.File, Item, error) {
	if err := ctx.Err(); err != nil {
		return nil, Item{}, err
	}
	item, err := s.repository.ItemByID(ctx, id)
	if err != nil {
		return nil, Item{}, err
	}
	if item.IsDir || !isAudioFile(item.Path) {
		return nil, Item{}, ErrItemNotFound
	}
	relativePath, err := s.RelativePath(item)
	if err != nil {
		return nil, Item{}, fmt.Errorf("validate audio file path: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, Item{}, err
	}
	file, err := s.rootFS.Open(filepath.FromSlash(relativePath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Item{}, ErrItemNotFound
		}
		return nil, Item{}, fmt.Errorf("open audio file %q: %w", relativePath, err)
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, Item{}, fmt.Errorf("inspect opened audio file %q: %w", relativePath, err)
	}
	if !openedInfo.Mode().IsRegular() {
		_ = file.Close()
		return nil, Item{}, ErrItemNotFound
	}
	return file, item, nil
}

func (s *Scanner) Children(ctx context.Context, id int64) ([]Item, error) {
	return s.repository.Children(ctx, id)
}

func (s *Scanner) SearchArtists(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error) {
	return s.repository.SearchArtists(ctx, rootID, query, offset, limit)
}

func (s *Scanner) SearchAlbums(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error) {
	return s.repository.SearchAlbums(ctx, rootID, query, offset, limit)
}

func (s *Scanner) SearchSongs(ctx context.Context, rootID int64, query string, offset, limit int) ([]Item, error) {
	return s.repository.SearchSongs(ctx, rootID, query, offset, limit)
}

func (s *Scanner) Books(ctx context.Context, query string, afterID int64, limit int) ([]Item, error) {
	return s.repository.Books(ctx, s.root, query, afterID, limit)
}

func (s *Scanner) Book(ctx context.Context, id int64) (Item, error) {
	item, err := s.repository.ItemByID(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if item.Library != s.root || !item.IsDir || !item.IsAlbum {
		return Item{}, ErrItemNotFound
	}
	if _, err := s.relativePath(item.Path, true); err != nil {
		return Item{}, fmt.Errorf("validate book path: %w", err)
	}
	return item, nil
}

func (s *Scanner) coverPath(item Item) (string, error) {
	if item.Library != s.root {
		return "", ErrItemNotFound
	}
	path := item.Path
	if !item.IsDir {
		path = item.ParentPath
	}
	relative, err := s.relativePath(path, true)
	if err != nil {
		return "", fmt.Errorf("validate selected cover path: %w", err)
	}
	return filepath.ToSlash(relative), nil
}

func (s *Scanner) BookSelectedCover(ctx context.Context, id int64) (bool, error) {
	item, err := s.Book(ctx, id)
	if err != nil {
		return false, err
	}
	path, err := s.coverPath(item)
	if err != nil {
		return false, err
	}
	return s.repository.HasSelectedCover(ctx, s.root, path)
}

func (s *Scanner) SaveBookCover(ctx context.Context, id int64, cover SelectedCover) error {
	item, err := s.Book(ctx, id)
	if err != nil {
		return err
	}
	relative, err := s.relativePath(item.Path, true)
	if err != nil {
		return err
	}
	return s.repository.SaveSelectedCover(ctx, s.root, filepath.ToSlash(relative), cover)
}

func (s *Scanner) DeleteBookCover(ctx context.Context, id int64) error {
	item, err := s.Book(ctx, id)
	if err != nil {
		return err
	}
	relative, err := s.relativePath(item.Path, true)
	if err != nil {
		return err
	}
	return s.repository.DeleteSelectedCover(ctx, s.root, filepath.ToSlash(relative))
}

type CoverArt struct {
	io.ReadSeekCloser
	Name        string
	ContentType string
	ModifiedAt  time.Time
}

type memoryCover struct{ *bytes.Reader }

func (memoryCover) Close() error { return nil }

func (s *Scanner) CoverArt(ctx context.Context, id int64) (CoverArt, error) {
	item, err := s.repository.ItemByID(ctx, id)
	if err != nil {
		return CoverArt{}, err
	}
	path, err := s.coverPath(item)
	if err != nil {
		return CoverArt{}, err
	}
	selected, err := s.repository.SelectedCover(ctx, s.root, path)
	if err == nil {
		// Avoid reusing a folder image's Last-Modified validator for a new selection.
		return CoverArt{
			ReadSeekCloser: memoryCover{bytes.NewReader(selected.Data)},
			Name:           "cover", ContentType: selected.ContentType,
		}, nil
	}
	if !errors.Is(err, ErrCoverArtNotFound) {
		return CoverArt{}, err
	}
	file, contentType, err := s.OpenCoverArt(ctx, id)
	if err != nil {
		return CoverArt{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return CoverArt{}, errors.Join(fmt.Errorf("inspect cover art: %w", err), file.Close())
	}
	return CoverArt{ReadSeekCloser: file, Name: info.Name(), ContentType: contentType, ModifiedAt: info.ModTime()}, nil
}

func (s *Scanner) HasCoverArt(ctx context.Context, id int64) (bool, error) {
	item, err := s.repository.ItemByID(ctx, id)
	if err != nil {
		return false, err
	}
	path, err := s.coverPath(item)
	if err != nil {
		return false, err
	}
	selected, err := s.repository.HasSelectedCover(ctx, s.root, path)
	if err != nil || selected {
		return selected, err
	}
	file, _, err := s.OpenCoverArt(ctx, id)
	if errors.Is(err, ErrCoverArtNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := file.Close(); err != nil {
		return false, fmt.Errorf("close cover art file: %w", err)
	}
	return true, nil
}

func (s *Scanner) OpenCoverArt(ctx context.Context, id int64) (*os.File, string, error) {
	item, err := s.repository.ItemByID(ctx, id)
	if err != nil {
		return nil, "", err
	}
	directories := []string{item.Path}
	if !item.IsDir {
		directories[0] = item.ParentPath
	} else if item.Path != s.root {
		directories = append(directories, filepath.Dir(item.Path))
	}
	for _, directory := range directories {
		if directory == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		relativeDirectory, err := s.relativePath(directory, true)
		if err != nil {
			return nil, "", fmt.Errorf("validate cover art directory: %w", err)
		}
		directoryFile, err := s.rootFS.Open(relativeDirectory)
		if err != nil {
			return nil, "", fmt.Errorf("open cover art directory %q: %w", relativeDirectory, err)
		}
		entries, readErr := directoryFile.ReadDir(-1)
		closeErr := directoryFile.Close()
		if readErr != nil {
			return nil, "", fmt.Errorf("read cover art directory %q: %w", relativeDirectory, errors.Join(readErr, closeErr))
		}
		if closeErr != nil {
			return nil, "", fmt.Errorf("close cover art directory %q: %w", relativeDirectory, closeErr)
		}
		sort.Slice(entries, func(i, j int) bool {
			left, right := coverArtRank(entries[i].Name()), coverArtRank(entries[j].Name())
			if left != right {
				return left < right
			}
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || entry.Name() == "" ||
				strings.HasPrefix(entry.Name(), ".") || coverArtRank(entry.Name()) == 5 {
				continue
			}
			relativePath := filepath.Join(relativeDirectory, entry.Name())
			file, err := s.rootFS.Open(relativePath)
			if err != nil {
				return nil, "", fmt.Errorf("open cover art file %q: %w", entry.Name(), err)
			}
			openedInfo, err := file.Stat()
			if err != nil {
				_ = file.Close()
				return nil, "", fmt.Errorf("inspect opened cover art file %q: %w", entry.Name(), err)
			}
			if !openedInfo.Mode().IsRegular() {
				_ = file.Close()
				continue
			}
			contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(entry.Name())))
			if contentType == "" {
				var header [512]byte
				n, readErr := file.Read(header[:])
				if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
					_ = file.Close()
					return nil, "", fmt.Errorf("read cover art header %q: %w", entry.Name(), readErr)
				}
				contentType = http.DetectContentType(header[:n])
				if _, err := file.Seek(0, 0); err != nil {
					_ = file.Close()
					return nil, "", fmt.Errorf("rewind cover art file %q: %w", entry.Name(), err)
				}
			}
			return file, contentType, nil
		}
	}
	return nil, "", ErrCoverArtNotFound
}

func coverArtRank(name string) int {
	switch strings.ToLower(name) {
	case "cover.jpg":
		return 0
	case "cover.png":
		return 1
	case "cover.gif":
		return 2
	case "folder.jpg":
		return 3
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".gif", ".png":
		return 4
	default:
		return 5
	}
}

func (s *Scanner) scan(ctx context.Context, allowRemovals bool) error {
	rootInfo, err := os.Stat(s.root)
	if err != nil {
		return fmt.Errorf("inspect library root: %w", err)
	}
	if !rootInfo.IsDir() {
		return errors.New("library root is not a directory")
	}
	ffprobe, probeErr := exec.LookPath("ffprobe")
	if probeErr != nil {
		s.logger.Printf("audio durations unavailable: ffprobe is not installed or not on PATH")
	}

	rootName := filepath.Base(s.root)
	if rootName == string(filepath.Separator) || rootName == "." {
		rootName = s.root
	}
	items := []Item{{
		Library:    s.root,
		Path:       s.root,
		Name:       rootName,
		Title:      rootName,
		IsRoot:     true,
		IsDir:      true,
		ModifiedAt: rootInfo.ModTime(),
	}}
	directories := map[string]int{s.root: 0}
	scanned := 1
	s.setCount(scanned)

	err = filepath.WalkDir(s.root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("read library path %q: %w", path, walkErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == s.root {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if excludedName(entry.Name()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		resolved, err := resolveInside(s.root, path)
		if err != nil {
			return fmt.Errorf("validate library path %q: %w", path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return fmt.Errorf("inspect library path %q: %w", resolved, err)
		}

		item := Item{
			Library:    s.root,
			Path:       resolved,
			ParentPath: filepath.Dir(resolved),
			Name:       filepath.Base(resolved),
			Title:      filepath.Base(resolved),
			IsDir:      info.IsDir(),
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
		}
		if info.IsDir() {
			directories[resolved] = len(items)
			items = append(items, item)
			scanned++
			s.setCount(scanned)
			return nil
		}
		if !isAudioFile(resolved) {
			return nil
		}

		metadata, err := readID3(resolved)
		if err != nil {
			relativePath, relativeErr := filepath.Rel(s.root, resolved)
			if relativeErr != nil {
				relativePath = filepath.Base(resolved)
			}
			s.logger.Printf("read audio tags for %q: %s", filepath.ToSlash(relativePath), s.redactLibraryPath(err.Error()))
		}
		if metadata.Title != "" {
			item.Title = metadata.Title
		} else {
			item.Title = strings.TrimSuffix(item.Name, filepath.Ext(item.Name))
		}
		item.Artist = metadata.Artist
		item.Album = metadata.Album
		item.Track = metadata.Track
		if probeErr == nil {
			relative, err := s.relativePath(resolved, false)
			if err != nil {
				return fmt.Errorf("validate audio duration path: %w", err)
			}
			file, err := s.rootFS.Open(relative)
			if err != nil {
				return fmt.Errorf("open audio for duration: %w", err)
			}
			duration, durationErr := probeDuration(ctx, ffprobe, file)
			closeErr := file.Close()
			if closeErr != nil {
				return fmt.Errorf("close audio after duration probe: %w", closeErr)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if durationErr != nil {
				s.logger.Printf("read audio duration for %q: %v", filepath.ToSlash(relative), durationErr)
				item.Unreadable = unreadableAudio(durationErr)
			} else {
				item.Duration = &duration
			}
		}
		items = append(items, item)
		if item.ParentPath != s.root {
			if parentIndex, ok := directories[item.ParentPath]; ok {
				album := &items[parentIndex]
				album.IsAlbum = true
				if album.Album == "" {
					album.Album = metadata.Album
				}
				if album.Artist == "" {
					album.Artist = metadata.Artist
				}
			}
		}
		if metadata.Artist != "" {
			for parentPath := item.ParentPath; parentPath != s.root; parentPath = filepath.Dir(parentPath) {
				if parentIndex, ok := directories[parentPath]; ok && items[parentIndex].Artist == "" {
					items[parentIndex].Artist = metadata.Artist
				}
			}
		}
		scanned++
		s.setCount(scanned)
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk library folder: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	save := s.repository.SaveScan
	if guarded, ok := s.repository.(GuardedRepository); ok && !allowRemovals {
		save = guarded.SaveGuardedScan
	}
	if _, err := save(ctx, s.root, items); err != nil {
		return fmt.Errorf("save library scan: %w", err)
	}
	return nil
}

func (s *Scanner) setCount(count int) {
	s.mu.Lock()
	s.status.Count = count
	s.mu.Unlock()
}

func (s *Scanner) redactLibraryPath(message string) string {
	return strings.ReplaceAll(message, s.root, "<library>")
}

func resolveInside(root, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil {
		return "", err
	}
	if relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("path resolves outside the library folder")
	}
	return resolved, nil
}

func excludedName(name string) bool {
	return (strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "..")) ||
		strings.HasPrefix(name, "@eaDir") || name == "Thumbs.db"
}

func isAudioFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3", ".ogg", ".oga", ".aac", ".m4a", ".m4b", ".flac", ".wav",
		".wma", ".aif", ".aiff", ".ape", ".mpc", ".shn", ".mka", ".opus":
		return true
	default:
		return false
	}
}

func IndexGroup(name string) string {
	for _, r := range strings.TrimSpace(name) {
		if !unicode.IsLetter(r) {
			return "#"
		}
		return string(unicode.ToUpper(r))
	}
	return "#"
}
