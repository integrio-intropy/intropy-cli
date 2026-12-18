package xregistry

import (
	"reflect"
	"testing"
)

func TestXSDReferencesFindsEveryPulledInDocument(t *testing.T) {
	for _, tc := range []struct {
		name string
		xsd  string
		want []string
	}{
		{"self-contained", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"><xs:element name="a"/></xs:schema>`, nil},
		{"namespace-only import", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"><xs:import namespace="urn:x"/></xs:schema>`, nil},
		{"registry import", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"><xs:import namespace="urn:x" schemaLocation="/schemagroups/g/schemas/s/versions/1"/></xs:schema>`, []string{"/schemagroups/g/schemas/s/versions/1"}},
		{"relative import", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"><xs:import namespace="urn:x" schemaLocation='common.xsd'/></xs:schema>`, []string{"common.xsd"}},
		{"include, redefine, override", `<schema xmlns="http://www.w3.org/2001/XMLSchema"><include schemaLocation="a.xsd"/><redefine schemaLocation="b.xsd"/><override schemaLocation="https://example.org/c.xsd"/></schema>`, []string{"a.xsd", "b.xsd", "https://example.org/c.xsd"}},
		{"another namespace's import element", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:o="urn:other"><xs:annotation><xs:appinfo><o:import schemaLocation="x.xsd"/></xs:appinfo></xs:annotation></xs:schema>`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := xsdReferences([]byte(tc.xsd))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("refs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestXSDReferencesRefusesBrokenXML(t *testing.T) {
	if _, err := xsdReferences([]byte(`<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"><xs:import`)); err == nil {
		t.Error("want a parse error")
	}
}
