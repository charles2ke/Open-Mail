package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func parseDAVXML(body string) (*xmlNode, error) {
	d := &davReq{
		r: httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)),
		w: httptest.NewRecorder(),
	}
	return d.readXML()
}

func TestReadXMLTextAccumulation(t *testing.T) {
	root, err := parseDAVXML(`<root>before&amp;middle<child>nested&amp;text</child>after&#33;end</root>`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := root.text.String(), "before&middleafter!end"; got != want {
		t.Errorf("root text = %q, want %q", got, want)
	}
	if got, want := root.children[0].text.String(), "nested&text"; got != want {
		t.Errorf("child text = %q, want %q", got, want)
	}
	root, err = parseDAVXML("<root>" + strings.Repeat("<![CDATA[x]]>", 10000) + "</root>")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := root.text.String(), strings.Repeat("x", 10000); got != want {
		t.Errorf("fragmented text length = %d, want %d", len(got), len(want))
	}
}

func TestReadXMLBounds(t *testing.T) {
	t.Run("body size", func(t *testing.T) {
		const wrapper = "<x></x>"
		body := "<x>" + strings.Repeat("a", maxDAVXML-len(wrapper)) + "</x>"
		if _, err := parseDAVXML(body); err != nil {
			t.Fatalf("body at limit rejected: %v", err)
		}
		if _, err := parseDAVXML(body + " "); err == nil {
			t.Fatal("body over limit accepted")
		} else {
			var maxErr *http.MaxBytesError
			if !errors.As(err, &maxErr) {
				t.Fatalf("body over limit returned %T, want *http.MaxBytesError", err)
			}
		}
	})

	t.Run("nesting depth", func(t *testing.T) {
		bodyAtLimit := strings.Repeat("<x>", 32) + strings.Repeat("</x>", 32)
		if _, err := parseDAVXML(bodyAtLimit); err != nil {
			t.Fatalf("nesting at limit rejected: %v", err)
		}
		bodyOverLimit := strings.Repeat("<x>", 33) + strings.Repeat("</x>", 33)
		if _, err := parseDAVXML(bodyOverLimit); err == nil {
			t.Fatal("nesting over limit accepted")
		} else {
			var davErr *davError
			if !errors.As(err, &davErr) || davErr.msg != "the XML is nested too deeply" {
				t.Fatalf("nesting over limit returned %v", err)
			}
		}
	})
}
