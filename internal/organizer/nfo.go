package organizer

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/mtt-project/mtt/internal/fsutil"
)

type MovieNFO struct {
	XMLName       xml.Name    `xml:"movie"`
	Title         string      `xml:"title"`
	OriginalTitle string      `xml:"originaltitle,omitempty"`
	SortTitle     string      `xml:"sorttitle,omitempty"`
	Plot          string      `xml:"plot,omitempty"`
	OriginalPlot  string      `xml:"originalplot,omitempty"`
	Outline       string      `xml:"outline,omitempty"`
	Runtime       int         `xml:"runtime,omitempty"`
	Rating        float64     `xml:"rating,omitempty"`
	Year          string      `xml:"year,omitempty"`
	Premiered     string      `xml:"premiered,omitempty"`
	ReleaseDate   string      `xml:"releasedate,omitempty"`
	Num           string      `xml:"num,omitempty"`
	ID            string      `xml:"id,omitempty"`
	UniqueIDs     []UniqueID  `xml:"uniqueid,omitempty"`
	Studio        string      `xml:"studio,omitempty"`
	Maker         string      `xml:"maker,omitempty"`
	Label         string      `xml:"label,omitempty"`
	Director      string      `xml:"director,omitempty"`
	Set           *MovieSet   `xml:"set,omitempty"`
	Actors        []NFOActor  `xml:"actor,omitempty"`
	Genres        []string    `xml:"genre,omitempty"`
	Tags          []string    `xml:"tag,omitempty"`
	Poster        string      `xml:"poster,omitempty"`
	Fanart        string      `xml:"fanart,omitempty"`
	Thumb         string      `xml:"thumb,omitempty"`
}

type UniqueID struct {
	Type    string `xml:"type,attr"`
	Default bool   `xml:"default,attr,omitempty"`
	Value   string `xml:",chardata"`
}

type MovieSet struct {
	Name string `xml:"name"`
}

type NFOActor struct {
	Name  string `xml:"name"`
	Type  string `xml:"type,omitempty"`
	Thumb string `xml:"thumb,omitempty"`
}

// MarshalNFO serializes MovieNFO to clean UTF-8 XML without illegal XML 1.0 control characters.
func MarshalNFO(nfo *MovieNFO) ([]byte, error) {
	// Deduplicate and sort genres & tags deterministically
	nfo.Genres = dedupSort(nfo.Genres)
	nfo.Tags = dedupSort(nfo.Tags)

	raw, err := xml.MarshalIndent(nfo, "", "  ")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.Write(stripIllegalXMLBytes(raw))
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// ReadNFO reads an existing NFO file, automatically stripping UTF-8 BOM so retranslate/reorganize never fail.
func ReadNFO(path string) (*MovieNFO, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	raw = stripIllegalXMLBytes(raw)
	var nfo MovieNFO
	if err := xml.Unmarshal(raw, &nfo); err != nil {
		return nil, fmt.Errorf("parse NFO %s: %w", path, err)
	}
	return &nfo, nil
}

// WriteNFOAtomic locks the path and atomically stages NFO in localTmpDir before writing.
func WriteNFOAtomic(locker *fsutil.PathLocker, nfoPath string, nfo *MovieNFO, localTmpDir string) error {
	if strings.TrimSpace(nfo.Title) == "" && strings.TrimSpace(nfo.Num) == "" {
		return fmt.Errorf("refusing to write empty NFO to %s", nfoPath)
	}
	data, err := MarshalNFO(nfo)
	if err != nil {
		return err
	}
	unlock := locker.Lock(nfoPath)
	defer unlock()
	return fsutil.AtomicWriteFile(nfoPath, data, localTmpDir)
}

func dedupSort(in []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func stripIllegalXMLBytes(b []byte) []byte {
	s := strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, string(b))
	return []byte(s)
}
