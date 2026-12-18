package xregistry

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
)

// xsdNamespace is the XML Schema namespace whose elements pull in other
// schema documents.
const xsdNamespace = "http://www.w3.org/2001/XMLSchema"

// xsdReferences lists the schema documents an XSD pulls in: the
// schemaLocation of every import, include, redefine and override, whether
// it names another registry schema (/schemagroups/...), a relative file
// (common.xsd) or a URL. An import without a schemaLocation names only a
// namespace and pulls in nothing.
func xsdReferences(body []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	// The schemas are UTF-8 or ASCII-compatible; a declared encoding the
	// decoder does not know is read as is, the attributes it needs are ASCII.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	var refs []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return refs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("parse XSD: %w", err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Space != xsdNamespace {
			continue
		}
		switch el.Name.Local {
		case "import", "include", "redefine", "override":
		default:
			continue
		}
		for _, a := range el.Attr {
			if a.Name.Local == "schemaLocation" && a.Name.Space == "" && a.Value != "" {
				refs = append(refs, a.Value)
			}
		}
	}
}
