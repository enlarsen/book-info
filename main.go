package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Container struct {
	XMLName   xml.Name  `xml:"container"`
	Rootfiles []Rootfile `xml:"rootfiles>rootfile"`
}

type Rootfile struct {
	FullPath  string `xml:"full-path,attr"`
	MediaType string `xml:"media-type,attr"`
}

type Package struct {
	XMLName  xml.Name  `xml:"package"`
	Metadata Metadata  `xml:"metadata"`
	Manifest Manifest  `xml:"manifest"`
	Spine    Spine     `xml:"spine"`
}

type Metadata struct {
	Titles      []string `xml:"title"`
	Creators    []Creator `xml:"creator"`
	Language    string   `xml:"language"`
	Description string   `xml:"description"`
	Rights      string   `xml:"rights"`
	Identifiers []Identifier `xml:"identifier"`
	Metas       []Meta   `xml:"meta"`
}

type Creator struct {
	Text   string `xml:",chardata"`
	FileAs string `xml:"file-as,attr"`
	Role   string `xml:"role,attr"`
}

type Identifier struct {
	Text   string `xml:",chardata"`
	ID     string `xml:"id,attr"`
	Scheme string `xml:"scheme,attr"`
}

type Meta struct {
	Name    string `xml:"name,attr"`
	Content string `xml:"content,attr"`
}

type Manifest struct {
	Items []ManifestItem `xml:"item"`
}

type ManifestItem struct {
	ID        string `xml:"id,attr"`
	Href      string `xml:"href,attr"`
	MediaType string `xml:"media-type,attr"`
}

type Spine struct {
	Toc      string      `xml:"toc,attr"`
	ItemRefs []SpineItem `xml:"itemref"`
}

type SpineItem struct {
	IDRef string `xml:"idref,attr"`
}

type NCX struct {
	XMLName xml.Name `xml:"ncx"`
	DocTitle struct {
		Text string `xml:"text"`
	} `xml:"docTitle"`
	NavMap NavMap `xml:"navMap"`
}

type NavMap struct {
	NavPoints []NavPoint `xml:"navPoint"`
}

type NavPoint struct {
	ID        string     `xml:"id,attr"`
	PlayOrder int        `xml:"playOrder,attr"`
	NavLabel  NavLabel   `xml:"navLabel"`
	Content   struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	NavPoints []NavPoint `xml:"navPoint"`
}

type NavLabel struct {
	Text string `xml:"text"`
}

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)
var whitespaceRe = regexp.MustCompile(`\s+`)
var titleTagRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func main() {
	args := os.Args[1:]
	recursive := false
	markdown := false

	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "-r", "-R":
			recursive = true
		case "-md", "--md":
			markdown = true
		default:
			fmt.Fprintf(os.Stderr, "Unknown flag: %s\n", args[0])
			os.Exit(1)
		}
		args = args[1:]
	}

	if len(args) == 0 {
		fmt.Println("Usage: book-info [-r] [-md] <epub-file|directory> ...")
		os.Exit(1)
	}

	var epubFiles []string
	for _, arg := range args {
		files, err := findEpubs(arg, recursive)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		epubFiles = append(epubFiles, files...)
	}

	if len(epubFiles) == 0 {
		fmt.Fprintln(os.Stderr, "No .epub files found")
		os.Exit(1)
	}

	for i, f := range epubFiles {
		if len(epubFiles) > 1 {
			if i > 0 {
				fmt.Println()
			}
			if !markdown {
				fmt.Printf("File: %s\n", f)
			}
		}
		if err := processEpub(f, markdown); err != nil {
			fmt.Fprintf(os.Stderr, "Error processing %s: %v\n", f, err)
		}
	}
}

func findEpubs(arg string, recursive bool) ([]string, error) {
	info, err := os.Stat(arg)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return []string{arg}, nil
	}

	var files []string
	walk := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if !recursive && path != arg {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".epub") {
			files = append(files, path)
		}
		return nil
	}
	if err := filepath.WalkDir(arg, walk); err != nil {
		return nil, err
	}

	sort.Strings(files)
	return files, nil
}

type chapterInfo struct {
	label string
	words int
}

func processEpub(path string, markdown bool) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("opening epub: %w", err)
	}
	defer r.Close()

	opfPath, err := findOPF(r)
	if err != nil {
		return err
	}

	opfData, err := readZipFile(r, opfPath)
	if err != nil {
		return fmt.Errorf("reading OPF: %w", err)
	}

	var pkg Package
	if err := xml.Unmarshal(opfData, &pkg); err != nil {
		return fmt.Errorf("parsing OPF: %w", err)
	}

	ncxLabels := buildNCXLabels(r, pkg)

	dcFields := parseDCMetadata(opfData)

	baseDir := ""
	if idx := strings.LastIndex(opfPath, "/"); idx >= 0 {
		baseDir = opfPath[:idx+1]
	}

	var chapters []chapterInfo
	var totalWords int

	for _, ref := range pkg.Spine.ItemRefs {
		href := resolveHref(ref.IDRef, &pkg.Manifest)
		if href == "" {
			continue
		}

		fullPath := baseDir + href
		xhtmlData, err := readZipFile(r, fullPath)
		if err != nil {
			continue
		}

		text := stripHTML(string(xhtmlData))
		words := countWords(text)

		cleanHref := href
		if idx := strings.IndexByte(href, '#'); idx >= 0 {
			cleanHref = href[:idx]
		}
		label := ncxLabels[cleanHref]
		if label == "" {
			label = extractTitle(xhtmlData)
		}
		if label == "" {
			label = href
		}

		if words == 0 {
			continue
		}

		chapters = append(chapters, chapterInfo{label, words})
		totalWords += words
	}

	if markdown {
		printMetadataMD(&pkg.Metadata, totalWords, path, dcFields)
		fmt.Println()
		printChaptersMD(chapters)
	} else {
		printMetadata(&pkg.Metadata, totalWords, dcFields)
		fmt.Println("\n--- Chapters ---")
		printChapters(chapters)
	}

	return nil
}

func findOPF(r *zip.ReadCloser) (string, error) {
	data, err := readZipFile(r, "META-INF/container.xml")
	if err != nil {
		return "", fmt.Errorf("reading container.xml: %w", err)
	}

	var container Container
	if err := xml.Unmarshal(data, &container); err != nil {
		return "", fmt.Errorf("parsing container.xml: %w", err)
	}

	for _, rf := range container.Rootfiles {
		if rf.MediaType == "application/oebps-package+xml" {
			return rf.FullPath, nil
		}
	}

	return "", fmt.Errorf("no OPF rootfile found in container.xml")
}

func readZipFile(r *zip.ReadCloser, name string) ([]byte, error) {
	for _, f := range r.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(rc)
		}
	}
	return nil, fmt.Errorf("file not found in epub: %s", name)
}

func resolveHref(idref string, manifest *Manifest) string {
	for _, item := range manifest.Items {
		if item.ID == idref {
			return item.Href
		}
	}
	return ""
}

func buildNCXLabels(r *zip.ReadCloser, pkg Package) map[string]string {
	labels := make(map[string]string)

	ncxID := pkg.Spine.Toc
	ncxHref := resolveHref(ncxID, &pkg.Manifest)
	if ncxHref == "" {
		return labels
	}

	opfPath, _ := findOPF(r)
	baseDir := ""
	if idx := strings.LastIndex(opfPath, "/"); idx >= 0 {
		baseDir = opfPath[:idx+1]
	}

	data, err := readZipFile(r, baseDir+ncxHref)
	if err != nil {
		return labels
	}

	var ncx NCX
	if err := xml.Unmarshal(data, &ncx); err != nil {
		return labels
	}

	var collectLabels func(nps []NavPoint)
	collectLabels = func(nps []NavPoint) {
		for _, np := range nps {
			src := np.Content.Src
			if idx := strings.IndexByte(src, '#'); idx >= 0 {
				src = src[:idx]
			}
			if src != "" && np.NavLabel.Text != "" {
				labels[src] = np.NavLabel.Text
			}
			if len(np.NavPoints) > 0 {
				collectLabels(np.NavPoints)
				// Don't overwrite parent label with child labels for the same file
			}
		}
	}
	collectLabels(ncx.NavMap.NavPoints)

	return labels
}

func parseDCMetadata(opfData []byte) map[string]string {
	dc := make(map[string]string)
	dec := xml.NewDecoder(bytes.NewReader(opfData))
	var inMetadata bool
	dcNS := "http://purl.org/dc/elements/1.1/"

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "metadata" {
				inMetadata = true
			} else if inMetadata {
				if t.Name.Space == dcNS {
					local := t.Name.Local
					var val string
					if err := dec.DecodeElement(&val, &t); err == nil {
						val = strings.TrimSpace(val)
						if val != "" {
							dc[local] = val
						}
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "metadata" {
				inMetadata = false
			}
		}
	}
	return dc
}

func printMetadata(m *Metadata, totalWords int, dcFields map[string]string) {
	fmt.Println("=== EPUB Metadata ===")

	for _, t := range m.Titles {
		fmt.Printf("  Title:       %s\n", t)
	}

	for _, c := range m.Creators {
		name := c.Text
		if name == "" && c.FileAs != "" {
			name = c.FileAs
		}
		role := c.Role
		if role == "" {
			role = "author"
		}
		fmt.Printf("  Creator:     %s (%s)\n", name, role)
	}

	if m.Language != "" {
		fmt.Printf("  Language:    %s\n", m.Language)
	}

	for _, id := range m.Identifiers {
		if id.Scheme != "" {
			fmt.Printf("  Identifier:  %s (%s)\n", id.Text, id.Scheme)
		} else {
			fmt.Printf("  Identifier:  %s\n", id.Text)
		}
	}

	if m.Description != "" {
		desc := stripHTML(html.UnescapeString(m.Description))
		desc = strings.TrimSpace(desc)
		fmt.Printf("  Description: %s\n", desc)
	}

	if m.Rights != "" {
		fmt.Printf("  Rights:      %s\n", m.Rights)
	}

	if totalWords > 0 {
		fmt.Printf("  Total Words: %d\n", totalWords)
	}

	miscMetas := make(map[string]string)
	calibreMetas := []struct {
		name  string
		value string
	}{}

	for _, m := range m.Metas {
		if strings.HasPrefix(m.Name, "calibre:") {
			if m.Name == "calibre:series" || m.Name == "calibre:series_index" {
				calibreMetas = append(calibreMetas, struct {
					name  string
					value string
				}{strings.TrimPrefix(m.Name, "calibre:"), m.Content})
			}
		} else if m.Name == "generator" {
			miscMetas["Generator"] = m.Content
		} else if m.Name == "cover" {
			miscMetas["Cover"] = m.Content
		}
	}

	for _, cm := range calibreMetas {
		fmt.Printf("  %-13s%s\n", strings.Title(cm.name)+":", cm.value)
	}

	keys := make([]string, 0, len(miscMetas))
	for k := range miscMetas {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  %-13s%s\n", k+":", miscMetas[k])
	}

	printed := map[string]bool{"title": true, "creator": true, "language": true, "identifier": true, "description": true, "rights": true}
	dcKeys := make([]string, 0, len(dcFields))
	for k := range dcFields {
		dcKeys = append(dcKeys, k)
	}
	sort.Strings(dcKeys)
	for _, k := range dcKeys {
		if printed[k] {
			continue
		}
		fmt.Printf("  %-13s%s\n", k+":", dcFields[k])
	}
}

func printChapters(chapters []chapterInfo) {
	for _, ch := range chapters {
		fmt.Printf("  %-50s %5d words\n", ch.label, ch.words)
	}
}

func printMetadataMD(m *Metadata, totalWords int, path string, dcFields map[string]string) {
	title := ""
	for _, t := range m.Titles {
		title = t
	}
	creator := ""
	for _, c := range m.Creators {
		if c.Text != "" {
			creator = c.Text
		} else if c.FileAs != "" {
			creator = c.FileAs
		}
	}

	if title != "" {
		fmt.Printf("# %s\n\n", escMD(title))
	}
	if creator != "" {
		fmt.Printf("**%s**\n\n", escMD(creator))
	}

	if m.Description != "" {
		desc := stripHTML(html.UnescapeString(m.Description))
		desc = strings.TrimSpace(desc)
		fmt.Printf("> %s\n\n", escMD(desc))
	}

	fmt.Println("| Field | Value |")
	fmt.Println("|-------|-------|")
	fmt.Printf("| Path | %s |\n", escMD(path))

	if m.Language != "" {
		fmt.Printf("| Language | %s |\n", m.Language)
	}

	for _, id := range m.Identifiers {
		if id.Scheme != "" {
			fmt.Printf("| Identifier (%s) | %s |\n", id.Scheme, id.Text)
		} else {
			fmt.Printf("| Identifier | %s |\n", id.Text)
		}
	}

	if m.Rights != "" {
		fmt.Printf("| Rights | %s |\n", escMD(m.Rights))
	}

	if totalWords > 0 {
		fmt.Printf("| Total Words | %s |\n", formatInt(totalWords))
	}

	series := ""
	seriesIdx := ""
	for _, meta := range m.Metas {
		if meta.Name == "calibre:series" {
			series = meta.Content
		}
		if meta.Name == "calibre:series_index" {
			seriesIdx = meta.Content
		}
	}
	if series != "" {
		if seriesIdx != "" {
			fmt.Printf("| Series | %s #%s |\n", escMD(series), seriesIdx)
		} else {
			fmt.Printf("| Series | %s |\n", escMD(series))
		}
	}

	for _, meta := range m.Metas {
		if meta.Name == "generator" {
			fmt.Printf("| Generator | %s |\n", escMD(meta.Content))
		}
	}

	printedMD := map[string]bool{"title": true, "creator": true, "language": true, "identifier": true, "description": true, "rights": true}
	dcKeysMD := make([]string, 0, len(dcFields))
	for k := range dcFields {
		dcKeysMD = append(dcKeysMD, k)
	}
	sort.Strings(dcKeysMD)
	for _, k := range dcKeysMD {
		if printedMD[k] {
			continue
		}
		label := strings.Title(k)
		fmt.Printf("| %s | %s |\n", label, escMD(dcFields[k]))
	}
}

func printChaptersMD(chapters []chapterInfo) {
	maxLabel := 0
	for _, ch := range chapters {
		if len(ch.label) > maxLabel {
			maxLabel = len(ch.label)
		}
	}
	if maxLabel < 7 {
		maxLabel = 7
	}

	fmt.Printf("| %-*s |  Words |\n", maxLabel, "Chapter")
	fmt.Printf("|-%s-|-------:|\n", strings.Repeat("-", maxLabel))
	for _, ch := range chapters {
		fmt.Printf("| %-*s | %6s |\n", maxLabel, escMD(ch.label), formatInt(ch.words))
	}
}

func escMD(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func formatInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if n < 1000 {
		return s
	}
	var result []byte
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result = append(result, ',')
		}
		result = append(result, byte(c))
	}
	return string(result)
}

func stripHTML(s string) string {
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = whitespaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func countWords(s string) int {
	if s == "" {
		return 0
	}
	return len(strings.Fields(s))
}

func extractTitle(xhtmlData []byte) string {
	m := titleTagRe.FindSubmatch(xhtmlData)
	if len(m) >= 2 {
		return strings.TrimSpace(string(m[1]))
	}
	return ""
}
