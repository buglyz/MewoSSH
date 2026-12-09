package theme

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

const maxCustomFontFileSize = 32 << 20 // 32 MiB

// FontSlot identifies a user font by its role rather than its source name.
type FontSlot string

const (
	FontSlotSans  FontSlot = "sans"
	FontSlotSerif FontSlot = "serif"
	FontSlotMono  FontSlot = "mono"
)

// Label returns the neutral display name for the slot.
func (s FontSlot) Label() string {
	label, _ := s.names()
	return label
}

func (s FontSlot) names() (label, title string) {
	switch s {
	case FontSlotSans:
		return "自定义无衬线", "Sans"
	case FontSlotSerif:
		return "自定义衬线", "Serif"
	case FontSlotMono:
		return "自定义等宽", "Mono"
	default:
		return "", ""
	}
}

// CustomFontsConfig is the comparable, persisted selection of managed fonts.
type CustomFontsConfig struct {
	SansPath      string `json:"sans_path,omitempty"`
	SerifPath     string `json:"serif_path,omitempty"`
	MonoPath      string `json:"mono_path,omitempty"`
	UseMonoInTerm bool   `json:"use_mono_in_term,omitempty"`
}

func (c CustomFontsConfig) PathFor(slot FontSlot) string {
	switch slot {
	case FontSlotSans:
		return c.SansPath
	case FontSlotSerif:
		return c.SerifPath
	case FontSlotMono:
		return c.MonoPath
	default:
		return ""
	}
}

// WithPath returns a copy with the slot set or cleared.
func (c CustomFontsConfig) WithPath(slot FontSlot, path string) CustomFontsConfig {
	switch slot {
	case FontSlotSans:
		c.SansPath = path
	case FontSlotSerif:
		c.SerifPath = path
	case FontSlotMono:
		c.MonoPath = path
	}
	return c
}

func (c CustomFontsConfig) HasSlot(slot FontSlot) bool { return c.PathFor(slot) != "" }

func (c CustomFontsConfig) HasAny() bool {
	return c.SansPath != "" || c.SerifPath != "" || c.MonoPath != ""
}

// CustomFontManager imports fonts into a private, content-addressed library.
// Its operations are safe to run concurrently and perform disk I/O.
type CustomFontManager struct {
	dir     string
	mu      sync.Mutex
	aliases map[customFontKey]customFontEntry
}

type customFontKey struct {
	slot FontSlot
	path string
}

type customFontEntry struct {
	alias   string
	size    int64
	modTime time.Time
}

// NewCustomFontManager uses the fonts directory under dataDir.
func NewCustomFontManager(dataDir string) *CustomFontManager {
	return &CustomFontManager{
		dir:     filepath.Join(dataDir, "fonts"),
		aliases: make(map[customFontKey]customFontEntry),
	}
}

// ImportSlot registers a loadable font under the slot's alias and saves a
// managed copy. The source is unchanged, and identical bytes share a file.
func (m *CustomFontManager) ImportSlot(slot FontSlot, srcPath string) (storedPath, alias string, err error) {
	_, title := slot.names()
	if title == "" {
		return "", "", errors.New("无效的自定义字体槽位")
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", "", customFontIOError("读取字体文件失败", err)
	}
	data, err := readCustomFont(srcPath, info)
	if err != nil {
		return "", "", err
	}
	name, err := customFontFilename(data)
	if err != nil {
		return "", "", err
	}

	dst := filepath.Join(m.dir, name)
	key := customFontKey{slot, dst}
	m.mu.Lock()
	defer m.mu.Unlock()

	info, err = managedCustomFontInfo(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", customFontIOError("读取托管字体失败", err)
	}
	keep := false
	if info != nil && info.Size() == int64(len(data)) {
		if alias := m.cachedAlias(key, info); alias != "" {
			return dst, alias, nil
		}
		saved, err := readCustomFont(dst, info)
		if err != nil {
			return "", "", err
		}
		keep = bytes.Equal(saved, data)
	}

	alias, err = registerCustomFont(data, title, name)
	if err != nil {
		return "", "", err
	}
	if !keep {
		if err := os.MkdirAll(m.dir, 0o700); err != nil {
			return "", "", customFontIOError("创建字体目录失败", err)
		}
		if err := saveCustomFont(dst, data); err != nil {
			return "", "", customFontIOError("保存字体文件失败", err)
		}
		info, err = managedCustomFontInfo(dst)
		if err != nil {
			return "", "", customFontIOError("读取托管字体失败", err)
		}
	}
	m.aliases[key] = customFontEntry{alias, info.Size(), info.ModTime()}
	return dst, alias, nil
}

// EnsureLoaded registers a managed font after startup or a preference change.
// It only checks file metadata when the same slot and file are already loaded.
func (m *CustomFontManager) EnsureLoaded(slot FontSlot, path string) (alias string, err error) {
	_, title := slot.names()
	if title == "" {
		return "", errors.New("无效的自定义字体槽位")
	}
	path, err = m.managedPath(path)
	if err != nil {
		return "", err
	}

	key := customFontKey{slot, path}
	m.mu.Lock()
	defer m.mu.Unlock()

	info, err := managedCustomFontInfo(path)
	if err != nil {
		return "", customFontIOError("读取托管字体失败", err)
	}
	if alias := m.cachedAlias(key, info); alias != "" {
		return alias, nil
	}
	data, err := readCustomFont(path, info)
	if err != nil {
		return "", err
	}
	name, err := customFontFilename(data)
	if err != nil {
		return "", err
	}
	if filepath.Base(path) != name {
		return "", errors.New("托管字体文件已变更，请重新导入")
	}
	alias, err = registerCustomFont(data, title, name)
	if err != nil {
		return "", err
	}
	m.aliases[key] = customFontEntry{alias, info.Size(), info.ModTime()}
	return alias, nil
}

func (m *CustomFontManager) managedPath(path string) (string, error) {
	dir, err := filepath.Abs(m.dir)
	if err != nil {
		return "", customFontIOError("读取字体目录失败", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", customFontIOError("读取字体路径失败", err)
	}
	name, err := filepath.Rel(dir, abs)
	if path == "" || err != nil || name == "." || name == ".." || name != filepath.Base(name) {
		return "", errors.New("请选择已导入的字体文件")
	}
	return filepath.Join(m.dir, name), nil
}

func (m *CustomFontManager) cachedAlias(key customFontKey, info os.FileInfo) string {
	entry, ok := m.aliases[key]
	if ok && entry.size == info.Size() && entry.modTime.Equal(info.ModTime()) {
		return entry.alias
	}
	return ""
}

func managedCustomFontInfo(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("请选择一个字体文件")
	}
	return info, err
}

func readCustomFont(path string, info os.FileInfo) ([]byte, error) {
	if !info.Mode().IsRegular() {
		return nil, errors.New("请选择一个字体文件")
	}
	if info.Size() > maxCustomFontFileSize {
		return nil, errors.New("字体文件超过 32 MiB 上限")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, customFontIOError("读取字体文件失败", err)
	}
	defer file.Close()
	// Stat alone can't bound a read if the file grows after it is opened.
	data, err := io.ReadAll(io.LimitReader(file, maxCustomFontFileSize+1))
	if err != nil {
		return nil, customFontIOError("读取字体文件失败", err)
	}
	if len(data) > maxCustomFontFileSize {
		return nil, errors.New("字体文件超过 32 MiB 上限")
	}
	return data, nil
}

func customFontFilename(data []byte) (string, error) {
	var ext string
	if len(data) >= 4 {
		switch string(data[:4]) {
		case "\x00\x01\x00\x00", "true", "ttcf":
			ext = ".ttf"
		case "OTTO":
			ext = ".otf"
		}
	}
	if ext == "" {
		return "", errors.New("仅支持 .ttf / .otf 字体文件")
	}
	return fmt.Sprintf("%x%s", sha256.Sum256(data), ext), nil
}

func registerCustomFont(data []byte, title, name string) (string, error) {
	alias := fmt.Sprintf("Mewo Custom %s %s", title, name[:8])
	// The file read allocates these bytes. RegisterFont retains them, so
	// callers only read them afterward and never reuse the slice as a buffer.
	if err := ui.RegisterFont(data, alias); err != nil {
		return "", errors.New("字体文件无法加载")
	}
	return alias, nil
}

func saveCustomFont(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// Strip path details from errors surfaced to the UI.
func customFontIOError(action string, err error) error {
	switch e := err.(type) {
	case *os.PathError:
		err = e.Err
	case *os.LinkError:
		err = e.Err
	}
	return fmt.Errorf("%s：%w", action, err)
}

// ResolvedCustomFonts holds registered aliases and non-fatal errors for
// configured slots that could not be loaded.
type ResolvedCustomFonts struct {
	SansAlias  string
	SerifAlias string
	MonoAlias  string
	Errors     map[FontSlot]string
}

// EnsureAll attempts each configured slot independently.
func (m *CustomFontManager) EnsureAll(cfg CustomFontsConfig) ResolvedCustomFonts {
	var resolved ResolvedCustomFonts
	for _, item := range [...]struct {
		slot  FontSlot
		alias *string
	}{
		{FontSlotSans, &resolved.SansAlias},
		{FontSlotSerif, &resolved.SerifAlias},
		{FontSlotMono, &resolved.MonoAlias},
	} {
		path := cfg.PathFor(item.slot)
		if path == "" {
			continue
		}
		alias, err := m.EnsureLoaded(item.slot, path)
		if err != nil {
			if resolved.Errors == nil {
				resolved.Errors = make(map[FontSlot]string)
			}
			resolved.Errors[item.slot] = err.Error()
			continue
		}
		*item.alias = alias
	}
	return resolved
}

func (f ResolvedCustomFonts) UIFamily(choice FontChoice) string {
	var alias string
	switch choice {
	case FontCustomSans:
		alias = f.SansAlias
	case FontCustomSerif:
		alias = f.SerifAlias
	case FontCode:
		alias = f.MonoAlias
	}
	if alias != "" {
		return alias + ", " + UIFont
	}
	return choice.Family()
}

func (f ResolvedCustomFonts) CodeFamily(choice FontChoice) string {
	if f.MonoAlias != "" {
		return f.MonoAlias + ", " + MonoFont
	}
	return choice.CodeFamily()
}

func (f ResolvedCustomFonts) TerminalFamily(useMonoInTerm bool, defaultNerdFace string) string {
	fallback := defaultNerdFace + ", " + PrimaryFont + ", HarmonyOS Sans SC, monospace"
	if useMonoInTerm && f.MonoAlias != "" {
		return f.MonoAlias + ", " + fallback
	}
	return fallback
}
