package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
)

var ErrScanInProgress = errors.New("library scan is already running")

type Status struct {
	Scanning bool
	Count    int
	Error    string
}

type Scanner struct {
	root       string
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
	if logger == nil {
		logger = log.Default()
	}
	return &Scanner{root: resolved, repository: repository, logger: logger}, nil
}

func (s *Scanner) Start() error {
	s.mu.Lock()
	if s.status.Scanning {
		s.mu.Unlock()
		return nil
	}
	s.status = Status{Scanning: true}
	s.mu.Unlock()

	go func() {
		err := s.scan(context.Background())
		s.mu.Lock()
		s.status.Scanning = false
		if err != nil {
			s.status.Error = "Library scan failed; check the server logs."
			s.logger.Printf("scan library: %v", err)
		}
		s.mu.Unlock()
	}()
	return nil
}

func (s *Scanner) Scan(ctx context.Context) error {
	return s.scan(ctx)
}

func (s *Scanner) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Scanner) Libraries(ctx context.Context) ([]Item, error) {
	return s.repository.Libraries(ctx)
}

func (s *Scanner) ItemByID(ctx context.Context, id int64) (Item, error) {
	return s.repository.ItemByID(ctx, id)
}

func (s *Scanner) RelativePath(item Item) (string, error) {
	relative, err := filepath.Rel(s.root, item.Path)
	if err != nil {
		return "", fmt.Errorf("make library path relative: %w", err)
	}
	if relative == "." || relative == ".." || filepath.IsAbs(relative) ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("item path is outside the library folder")
	}
	return filepath.ToSlash(relative), nil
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
	path, err := resolveInside(s.root, item.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Item{}, ErrItemNotFound
		}
		return nil, Item{}, fmt.Errorf("validate audio file path %q: %w", item.Path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Item{}, ErrItemNotFound
		}
		return nil, Item{}, fmt.Errorf("inspect audio file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, Item{}, ErrItemNotFound
	}
	if err := ctx.Err(); err != nil {
		return nil, Item{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, Item{}, ErrItemNotFound
		}
		return nil, Item{}, fmt.Errorf("open audio file %q: %w", path, err)
	}
	openedInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, Item{}, fmt.Errorf("inspect opened audio file %q: %w", path, err)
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

func (s *Scanner) HasCoverArt(ctx context.Context, id int64) (bool, error) {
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
		resolvedDirectory, err := resolveInside(s.root, directory)
		if err != nil {
			return nil, "", fmt.Errorf("validate cover art directory %q: %w", directory, err)
		}
		entries, err := os.ReadDir(resolvedDirectory)
		if err != nil {
			return nil, "", fmt.Errorf("read cover art directory %q: %w", resolvedDirectory, err)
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
			path := filepath.Join(resolvedDirectory, entry.Name())
			resolvedPath, err := resolveInside(s.root, path)
			if err != nil {
				return nil, "", fmt.Errorf("validate cover art path %q: %w", path, err)
			}
			info, err := os.Stat(resolvedPath)
			if err != nil {
				return nil, "", fmt.Errorf("inspect cover art file %q: %w", resolvedPath, err)
			}
			if !info.Mode().IsRegular() {
				continue
			}
			file, err := os.Open(resolvedPath)
			if err != nil {
				return nil, "", fmt.Errorf("open cover art file %q: %w", resolvedPath, err)
			}
			openedInfo, err := file.Stat()
			if err != nil {
				_ = file.Close()
				return nil, "", fmt.Errorf("inspect opened cover art file %q: %w", resolvedPath, err)
			}
			if !openedInfo.Mode().IsRegular() {
				_ = file.Close()
				continue
			}
			contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(resolvedPath)))
			if contentType == "" {
				var header [512]byte
				n, readErr := file.Read(header[:])
				if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
					_ = file.Close()
					return nil, "", fmt.Errorf("read cover art header %q: %w", resolvedPath, readErr)
				}
				contentType = http.DetectContentType(header[:n])
				if _, err := file.Seek(0, 0); err != nil {
					_ = file.Close()
					return nil, "", fmt.Errorf("rewind cover art file %q: %w", resolvedPath, err)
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

func (s *Scanner) scan(ctx context.Context) error {
	rootInfo, err := os.Stat(s.root)
	if err != nil {
		return fmt.Errorf("inspect library root: %w", err)
	}
	if !rootInfo.IsDir() {
		return errors.New("library root is not a directory")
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
			s.logger.Printf("read audio tags for %q: %v", resolved, err)
		}
		if metadata.Title != "" {
			item.Title = metadata.Title
		} else {
			item.Title = strings.TrimSuffix(item.Name, filepath.Ext(item.Name))
		}
		item.Artist = metadata.Artist
		item.Album = metadata.Album
		item.Track = metadata.Track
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
	if _, err := s.repository.SaveScan(ctx, s.root, items); err != nil {
		return fmt.Errorf("save library scan: %w", err)
	}
	return nil
}

func (s *Scanner) setCount(count int) {
	s.mu.Lock()
	s.status.Count = count
	s.mu.Unlock()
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
