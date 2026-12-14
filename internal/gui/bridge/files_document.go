package bridge

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"
)

// Office and OpenDocument files are ZIP archives. Prefer an embedded
// thumbnail, otherwise show actual text from the document, the first slide
// or the worksheet. Never extract these archives to disk or load references.
func documentSample(data []byte, name string) []byte {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil
	}
	ext := strings.ToLower(path.Ext(name))
	if ext == ".zip" || ext == ".jar" {
		var names strings.Builder
		for _, f := range r.File {
			names.WriteString(f.Name)
			names.WriteByte('\n')
			if names.Len() > 4096 {
				break
			}
		}
		return []byte(names.String())
	}
	for _, f := range r.File {
		n := strings.ToLower(f.Name)
		if n == "docprops/thumbnail.jpeg" || n == "docprops/thumbnail.png" || n == "thumbnails/thumbnail.png" ||
			(ext == ".epub" && (path.Base(n) == "cover.jpg" || path.Base(n) == "cover.png")) {
			if img, err := readMember(f, 2<<20); err == nil {
				return img
			}
		}
	}
	for _, n := range []string{"word/document.xml", "ppt/slides/slide1.xml", "xl/sharedStrings.xml", "xl/worksheets/sheet1.xml", "content.xml"} {
		for _, f := range r.File {
			if f.Name != n {
				continue
			}
			data, err := readMember(f, 4<<20)
			if err != nil {
				continue
			}
			var text strings.Builder
			d := xml.NewDecoder(bytes.NewReader(data))
			for text.Len() < 64<<10 {
				token, err := d.Token()
				if err != nil {
					break
				}
				switch t := token.(type) {
				case xml.CharData:
					if s := strings.TrimSpace(string(t)); s != "" {
						text.WriteString(s)
						text.WriteByte(' ')
					}
				case xml.EndElement:
					switch t.Name.Local {
					case "p", "h", "row", "si":
						text.WriteByte('\n')
					}
				}
			}
			if text.Len() > 0 {
				return []byte(strings.TrimSpace(text.String()))
			}
		}
	}
	return nil
}

func readMember(f *zip.File, limit int64) ([]byte, error) {
	if f.UncompressedSize64 > uint64(limit) {
		return nil, io.ErrShortBuffer
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, limit))
}
