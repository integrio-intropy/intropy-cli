//go:build e2e

package template

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
)

// orderSchema is a registry message schema with a nested type, so the
// generated contract has more than one record.
const orderSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "%s",
  "type": "object",
  "required": ["orderId", "lines"],
  "properties": {
    "orderId": {"type": "string"},
    "lines": {"type": "array", "items": {"$ref": "#/$defs/line"}}
  },
  "$defs": {
    "line": {
      "type": "object",
      "required": ["sku", "quantity"],
      "properties": {"sku": {"type": "string"}, "quantity": {"type": "integer"}}
    }
  }
}`

// An extractor scaffolded for a pinned registry message, and publishing a
// second one, renders no hand-written payload record and stubbed bodies; its
// contracts project generates the types from the vendored schemas, and the
// extractor builds against them (INTROPY_E2E_DOTNET=1 runs the build).
func TestRealRegistryMessageExtractorBuildsAgainstGeneratedContracts(t *testing.T) {
	src, version := realTemplatesSource(t)
	system := t.TempDir()
	project := filepath.Join(system, "Contracts")
	pins := map[string]string{
		"io.example.orders.received":  "OrderReceived",
		"io.example.orders.confirmed": "OrderConfirmed",
	}
	for message, contract := range pins {
		if _, _, err := contracts.Vendor(project, contracts.Pin{
			Message:       message,
			Group:         "io.example.orders",
			Schema:        "/schemagroups/io.example.orders/schemas/" + contract,
			SchemaID:      contract,
			SchemaVersion: "/schemagroups/io.example.orders/schemas/" + contract + "/versions/1",
			Format:        "JsonSchema/draft/2020-12",
			Contract:      contract,
			Document:      []byte(strings.Replace(orderSchema, "%s", contract, 1)),
		}); err != nil {
			t.Fatal(err)
		}
	}

	outDir := filepath.Join(system, "order-extractor")
	var stderr bytes.Buffer
	_, err := Create(context.Background(), CreateOptions{
		Template:         "extractor",
		OutputDir:        outDir,
		Version:          version,
		NoInput:          true,
		Stdout:           &bytes.Buffer{},
		Stderr:           &stderr,
		Source:           src,
		SetValues:        map[string]any{"name": "OrderExtractor", "organization": "Example", "empty": false},
		PublishesMessage: "io.example.orders.received",
		AlsoPublishes:    []string{"io.example.orders.confirmed"},
		RenderValues: map[string]any{ReservedRegistryMessageKey: map[string]any{
			"message":       "io.example.orders.received",
			"schemaVersion": "/schemagroups/io.example.orders/schemas/OrderReceived/versions/1",
			"format":        "JsonSchema/draft/2020-12",
			"contract":      "OrderReceived",
		}},
		FixedValues: map[string]any{KeyPayloadType: "OrderReceived"},
	})
	if err != nil {
		t.Fatalf("Create: %v\nstderr: %s", err, stderr.String())
	}

	record, err := LoadScaffold(filepath.Join(outDir, ScaffoldRelPath))
	if err != nil {
		t.Fatal(err)
	}
	if record.Values["bodies"] != "stub" {
		t.Errorf("values.bodies = %v, want stub: the sample maps an order, not the registry type", record.Values["bodies"])
	}
	if also, _ := record.Values[KeyAlsoPublishes].([]any); len(also) != 1 || also[0] != "io.example.orders.confirmed" {
		t.Errorf("values.alsoPublishes = %v", record.Values[KeyAlsoPublishes])
	}
	if _, err := os.Stat(filepath.Join(project, "OrderReceived.cs")); !os.IsNotExist(err) {
		t.Errorf("the contracts project has a hand-written OrderReceived.cs (err %v); the build generates it", err)
	}
	for _, f := range []string{"Contracts.csproj", "build/generate-contracts.cs", "build/RegistryContracts.targets", contracts.LockFileName} {
		if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(f))); err != nil {
			t.Errorf("contracts project: %v", err)
		}
	}

	if os.Getenv("INTROPY_E2E_DOTNET") != "1" {
		t.Skip("INTROPY_E2E_DOTNET not set: skipping dotnet build")
	}
	// The solution: the source project references the contracts project, so
	// the build generates the contracts first and compiles the pipeline and
	// its tests against them.
	build := exec.Command("dotnet", "build", "--nologo", "OrderExtractor.slnx")
	build.Dir = outDir
	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("dotnet build: %v\n%s", err, out)
	}
	for _, project := range []string{"OrderExtractor ->", "OrderExtractor.Test.Unit ->", "OrderExtractor.Test.Integration ->", "Contracts ->"} {
		if !strings.Contains(string(out), project) {
			t.Errorf("dotnet build did not build %s:\n%s", strings.TrimSuffix(project, " ->"), out)
		}
	}
	for _, contract := range pins {
		generated := filepath.Join(project, "obj", "registry", contract+".g.cs")
		data, err := os.ReadFile(generated)
		if err != nil {
			t.Fatalf("generated contract: %v", err)
		}
		if !strings.Contains(string(data), "partial class "+contract) {
			t.Errorf("%s does not declare %s:\n%s", generated, contract, data)
		}
	}
}

// A loader and a gateway scaffolded for a pinned registry message with the
// sample bodies asked for still render stubs, and build against the type
// the contracts project generates; for an internal message they render and
// build the order sample, as before.
func TestRealRegistryMessageComponentsBuildAgainstGeneratedContracts(t *testing.T) {
	if os.Getenv("INTROPY_E2E_DOTNET") != "1" {
		t.Skip("INTROPY_E2E_DOTNET not set: skipping dotnet build")
	}
	src, version := realTemplatesSource(t)
	const message, contract = "io.example.orders.received", "OrderReceived"
	registryMessage := map[string]any{ReservedRegistryMessageKey: map[string]any{
		"message":       message,
		"schemaVersion": "/schemagroups/io.example.orders/schemas/OrderReceived/versions/1",
		"format":        "JsonSchema/draft/2020-12",
		"contract":      contract,
	}}
	for _, tc := range []struct {
		template, name string
		registry       bool
		sets           map[string]any
		opts           func(*CreateOptions)
	}{
		{"loader", "OrderLoader", true, map[string]any{KeyChannel: "order-events"}, func(o *CreateOptions) { o.SubscribeMessage = message }},
		{"gateway", "OrderGateway", true, nil, func(o *CreateOptions) { o.PublishesMessage = message }},
		{"loader", "OrderLoader", false, map[string]any{KeyChannel: "order-events"}, func(o *CreateOptions) { o.SubscribeMessage = message }},
		{"gateway", "OrderGateway", false, nil, func(o *CreateOptions) { o.PublishesMessage = message }},
	} {
		name := tc.template + "/internal"
		if tc.registry {
			name = tc.template + "/registry"
		}
		t.Run(name, func(t *testing.T) {
			system := t.TempDir()
			if tc.registry {
				if _, _, err := contracts.Vendor(filepath.Join(system, "Contracts"), contracts.Pin{
					Message:       message,
					Group:         "io.example.orders",
					Schema:        "/schemagroups/io.example.orders/schemas/" + contract,
					SchemaID:      contract,
					SchemaVersion: "/schemagroups/io.example.orders/schemas/" + contract + "/versions/1",
					Format:        "JsonSchema/draft/2020-12",
					Contract:      contract,
					Document:      []byte(strings.Replace(orderSchema, "%s", contract, 1)),
				}); err != nil {
					t.Fatal(err)
				}
			}
			sets := map[string]any{"name": tc.name, "organization": "Example", "empty": false}
			for k, v := range tc.sets {
				sets[k] = v
			}
			outDir := filepath.Join(system, tc.template)
			var stderr bytes.Buffer
			opts := CreateOptions{
				Template:     tc.template,
				OutputDir:    outDir,
				Version:      version,
				NoInput:      true,
				Stdout:       &bytes.Buffer{},
				Stderr:       &stderr,
				Source:       src,
				SetValues:    sets,
				RenderValues: registryMessage,
				FixedValues:  map[string]any{KeyPayloadType: contract},
			}
			if !tc.registry {
				// An internal message: no pin, no reserved value, and the
				// payload type the template derives. A loader's message has
				// a producer in its system; here it is declared on the flag.
				opts.RenderValues, opts.FixedValues = nil, nil
			}
			tc.opts(&opts)
			if _, err := Create(context.Background(), opts); err != nil {
				t.Fatalf("Create: %v\nstderr: %s", err, stderr.String())
			}
			record, err := LoadScaffold(filepath.Join(outDir, ScaffoldRelPath))
			if err != nil {
				t.Fatal(err)
			}
			want := "sample"
			if tc.registry {
				want = "stub"
			}
			if record.Values["bodies"] != want {
				t.Errorf("values.bodies = %v, want %s", record.Values["bodies"], want)
			}
			build := exec.Command("dotnet", "build", "--nologo", tc.name+".slnx")
			build.Dir = outDir
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("dotnet build: %v\n%s", err, out)
			}
		})
	}
}

// orderXSD is a registry message schema that is an XSD: the message travels
// as its XML document.
const orderXSD = `<?xml version="1.0" encoding="utf-8"?>
<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema" targetNamespace="http://example.io/orders/1.0" elementFormDefault="qualified">
  <xs:element name="Order">
    <xs:complexType><xs:sequence><xs:element name="Id" type="xs:string"/></xs:sequence></xs:complexType>
  </xs:element>
</xs:schema>
`

// A registry message whose schema is an XSD travels as its XML document: the
// contracts project generates a record carrying the document, not classes;
// an extractor publishes the document itself and a loader carries it on
// unchanged (its deserializer is complete, and its unit tests pass). A
// gateway refuses it: the framework's gateway publishes JSON only.
func TestRealRegistryXMLMessageComponentsCarryTheDocument(t *testing.T) {
	src, version := realTemplatesSource(t)
	const message, contract = "io.example.orders.received", "OrderReceived"
	renderValues := map[string]any{ReservedRegistryMessageKey: map[string]any{
		"message":       message,
		"schemaVersion": "/schemagroups/io.example.orders/schemas/OrderReceived/versions/1",
		"format":        "XSD/1.0",
		"contract":      contract,
	}}
	for _, tc := range []struct {
		template, name string
		sets           map[string]any
		opts           func(*CreateOptions)
		// files the component has for an XML message
		files []string
		// a test project whose tests matching filter run: the other
		// stubbed steps' tests fail by design. "" for none.
		test, filter string
		refused      string
	}{
		{template: "extractor", name: "OrderExtractor",
			opts:  func(o *CreateOptions) { o.PublishesMessage = message },
			files: []string{"src/Process/Serializer.cs"}},
		{template: "loader", name: "OrderLoader", sets: map[string]any{KeyChannel: "order-events"},
			opts: func(o *CreateOptions) { o.SubscribeMessage = message },
			test: "test/OrderLoader.Test.Unit", filter: "FullyQualifiedName~DeserializerTests"},
		{template: "gateway", name: "OrderGateway",
			opts:    func(o *CreateOptions) { o.PublishesMessage = message },
			refused: "a gateway cannot publish " + message},
	} {
		t.Run(tc.template, func(t *testing.T) {
			system := t.TempDir()
			project := filepath.Join(system, "Contracts")
			if _, _, err := contracts.Vendor(project, contracts.Pin{
				Message:       message,
				Group:         "io.example.orders",
				Schema:        "/schemagroups/io.example.orders/schemas/" + contract,
				SchemaID:      contract,
				SchemaVersion: "/schemagroups/io.example.orders/schemas/" + contract + "/versions/1",
				Format:        "XSD/1.0",
				Contract:      contract,
				Document:      []byte(orderXSD),
			}); err != nil {
				t.Fatal(err)
			}
			sets := map[string]any{"name": tc.name, "organization": "Example", "empty": false}
			for k, v := range tc.sets {
				sets[k] = v
			}
			outDir := filepath.Join(system, tc.template)
			var stderr bytes.Buffer
			opts := CreateOptions{
				Template:     tc.template,
				OutputDir:    outDir,
				Version:      version,
				NoInput:      true,
				Stdout:       &bytes.Buffer{},
				Stderr:       &stderr,
				Source:       src,
				SetValues:    sets,
				RenderValues: renderValues,
				FixedValues:  map[string]any{KeyPayloadType: contract},
			}
			tc.opts(&opts)
			_, err := Create(context.Background(), opts)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("Create: err = %v, want it to say %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Create: %v\nstderr: %s", err, stderr.String())
			}
			record, err := LoadScaffold(filepath.Join(outDir, ScaffoldRelPath))
			if err != nil {
				t.Fatal(err)
			}
			if record.Values["payloadEncoding"] != "xml" {
				t.Errorf("values.payloadEncoding = %v, want xml", record.Values["payloadEncoding"])
			}
			if _, err := os.Stat(filepath.Join(project, contract+".cs")); !os.IsNotExist(err) {
				t.Errorf("the contracts project has a hand-written %s.cs (err %v); the build generates it", contract, err)
			}
			for _, f := range tc.files {
				if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(f))); err != nil {
					t.Errorf("component: %v", err)
				}
			}

			if os.Getenv("INTROPY_E2E_DOTNET") != "1" {
				t.Skip("INTROPY_E2E_DOTNET not set: skipping dotnet build")
			}
			build := exec.Command("dotnet", "build", "--nologo", tc.name+".slnx")
			build.Dir = outDir
			out, err := build.CombinedOutput()
			if err != nil {
				t.Fatalf("dotnet build: %v\n%s", err, out)
			}
			generated, err := os.ReadFile(filepath.Join(project, "obj", "registry", contract+".g.cs"))
			if err != nil {
				t.Fatalf("generated contract: %v", err)
			}
			if !strings.Contains(string(generated), "partial record "+contract+"(byte[] Xml)") {
				t.Errorf("the generated contract does not carry the document:\n%s", generated)
			}
			if schemas, _ := filepath.Glob(filepath.Join(project, "obj", "registry", "*.Schemas.*")); len(schemas) != 0 {
				t.Errorf("generated XmlSerializer classes %v for a message that did not ask for them", schemas)
			}
			if tc.test != "" {
				test := exec.Command("dotnet", "test", "--nologo", "--no-build", tc.test, "--filter", tc.filter)
				test.Dir = outDir
				out, err := test.CombinedOutput()
				if err != nil {
					t.Fatalf("dotnet test %s: %v\n%s", tc.test, err, out)
				}
			}
		})
	}
}

// A contracts project scaffolded before the generator existed (a
// hand-written record, no build/ and no Directory.Build.targets) gains the
// generator when the next component is created beside it: the create-only
// fill adds the files, MSBuild picks Directory.Build.targets up without a
// change to the project file, and the generator leaves the hand-written
// contract alone while generating the new message's.
func TestRealRegistryContractsReachAProjectFromBeforeTheGenerator(t *testing.T) {
	src, version := realTemplatesSource(t)
	system := t.TempDir()
	project := filepath.Join(system, "Contracts")
	pin := func(message, contract string) {
		t.Helper()
		if _, _, err := contracts.Vendor(project, contracts.Pin{
			Message:       message,
			Group:         "io.example.orders",
			Schema:        "/schemagroups/io.example.orders/schemas/" + contract,
			SchemaID:      contract,
			SchemaVersion: "/schemagroups/io.example.orders/schemas/" + contract + "/versions/1",
			Format:        "JsonSchema/draft/2020-12",
			Contract:      contract,
			Document:      []byte(strings.Replace(orderSchema, "%s", contract, 1)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	create := func(opts CreateOptions) string {
		t.Helper()
		var stderr bytes.Buffer
		opts.Version, opts.NoInput, opts.Source = version, true, src
		opts.Stdout, opts.Stderr = &bytes.Buffer{}, &stderr
		if _, err := Create(context.Background(), opts); err != nil {
			t.Fatalf("Create %s: %v\nstderr: %s", opts.Template, err, stderr.String())
		}
		return stderr.String()
	}
	registryMessage := func(message, contract string) map[string]any {
		return map[string]any{ReservedRegistryMessageKey: map[string]any{
			"message":       message,
			"schemaVersion": "/schemagroups/io.example.orders/schemas/" + contract + "/versions/1",
			"format":        "JsonSchema/draft/2020-12",
			"contract":      contract,
		}}
	}

	// The first component, then the project turned back into one from an
	// earlier release: its contract written by hand, no generator.
	pin("io.example.orders.received", "OrderReceived")
	create(CreateOptions{
		Template:         "extractor",
		OutputDir:        filepath.Join(system, "order-extractor"),
		SetValues:        map[string]any{"name": "OrderExtractor", "organization": "Example"},
		PublishesMessage: "io.example.orders.received",
		RenderValues:     registryMessage("io.example.orders.received", "OrderReceived"),
		FixedValues:      map[string]any{KeyPayloadType: "OrderReceived"},
	})
	for _, f := range []string{"build", "Directory.Build.targets"} {
		if err := os.RemoveAll(filepath.Join(project, f)); err != nil {
			t.Fatal(err)
		}
	}
	handWritten := "namespace Contracts;\n\npublic sealed record OrderReceived(byte[] Xml);\n"
	if err := os.WriteFile(filepath.Join(project, "OrderReceived.cs"), []byte(handWritten), 0o644); err != nil {
		t.Fatal(err)
	}
	csproj, err := os.ReadFile(filepath.Join(project, "Contracts.csproj"))
	if err != nil {
		t.Fatal(err)
	}

	// The next component, for a second pinned message.
	pin("io.example.orders.confirmed", "OrderConfirmed")
	stderr := create(CreateOptions{
		Template:         "loader",
		OutputDir:        filepath.Join(system, "order-loader"),
		SetValues:        map[string]any{"name": "OrderLoader", "organization": "Example", KeyChannel: "order-events"},
		SubscribeMessage: "io.example.orders.confirmed",
		RenderValues:     registryMessage("io.example.orders.confirmed", "OrderConfirmed"),
		FixedValues:      map[string]any{KeyPayloadType: "OrderConfirmed"},
	})
	for _, f := range []string{"Directory.Build.targets", "build/generate-contracts.cs", "build/RegistryContracts.targets"} {
		if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(f))); err != nil {
			t.Errorf("the fill did not add %s: %v\nstderr: %s", f, err, stderr)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(project, "OrderReceived.cs")); string(got) != handWritten {
		t.Errorf("the fill changed the hand-written OrderReceived.cs:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(project, "Contracts.csproj")); !bytes.Equal(got, csproj) {
		t.Errorf("the fill changed Contracts.csproj:\n%s", got)
	}

	if os.Getenv("INTROPY_E2E_DOTNET") != "1" {
		t.Skip("INTROPY_E2E_DOTNET not set: skipping dotnet build")
	}
	build := exec.Command("dotnet", "build", "--nologo", "OrderLoader.slnx")
	build.Dir = filepath.Join(system, "order-loader")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("dotnet build: %v\n%s", err, out)
	}
	registry := filepath.Join(project, "obj", "registry")
	if _, err := os.Stat(filepath.Join(registry, "OrderConfirmed.g.cs")); err != nil {
		t.Errorf("the new message's contract was not generated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(registry, "OrderReceived.g.cs")); !os.IsNotExist(err) {
		t.Errorf("the hand-written contract was generated too (err %v)", err)
	}

	// Deleting the hand-written file switches the message to the generated
	// type on the next build.
	if err := os.Remove(filepath.Join(project, "OrderReceived.cs")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("dotnet", "build", "--nologo", filepath.Join(project, "Contracts.csproj")).CombinedOutput(); err != nil {
		t.Fatalf("dotnet build Contracts: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(registry, "OrderReceived.g.cs")); err != nil {
		t.Errorf("deleting OrderReceived.cs did not generate it: %v", err)
	}
}
