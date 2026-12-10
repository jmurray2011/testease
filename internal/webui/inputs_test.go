package webui

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jmurray2011/testease/internal/inputbundle"
	"github.com/jmurray2011/testease/internal/library"
)

// An upload is kept by its digest, and a run form that picks it gets an
// input bundle naming those exact bytes in S3, fetched with the server's
// account.

func withLibrary(t *testing.T) (*Server, *library.Folder) {
	t.Helper()
	s, _ := serve(t)
	folder := &library.Folder{Dir: t.TempDir()}
	lib, err := library.New("s3://team/testease", folder)
	if err != nil {
		t.Fatal(err)
	}
	s.Library, s.AWSProfile, s.AWSRegion = lib, "lab", "eu-west-1"
	s.ScenarioRoot = "/scenarios"
	return s, folder
}

func TestAnUploadIsListedAndAPickedOneBecomesABundle(t *testing.T) {
	s, _ := withLibrary(t)
	rec := post(t, s.Handler(), "/api/inputs?name=agent-msi&filename=agent-1.2.msi", "v1.2 bytes")
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	list := decode[inputsView](t, get(t, s, "/api/inputs"))
	if len(list.Items) != 1 || list.Items[0].Filename != "agent-1.2.msi" || list.Library != "s3://team/testease/" {
		t.Fatalf("list = %+v", list)
	}
	item := list.Items[0]

	_, args, err := s.args(context.Background(), jobRequest{Kind: "run", Scenario: "hello", Inputs: map[string]string{"agent": "agent-msi@" + item.SHA256}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.HasSuffix(joined, "--aws-profile lab --aws-region eu-west-1") {
		t.Errorf("args = %s", joined)
	}
	var bundle string
	for i, a := range args {
		if a == "--input-bundle" {
			bundle = args[i+1]
		}
	}
	body, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatalf("bundle %q: %v", bundle, err)
	}
	var d inputbundle.Descriptor
	if err := yaml.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if got := d.Inputs["agent"]; got.S3 != item.Object || got.SHA256 != item.SHA256 || d.Schema != inputbundle.Schema {
		t.Errorf("bundle = %s", body)
	}

	for _, bad := range []map[string]string{
		{"agent": "agent-msi"},
		{"agent": "agent-msi@sha256:0000"},
		{"agent": "nothing@" + item.SHA256},
	} {
		if _, _, err := s.args(context.Background(), jobRequest{Kind: "run", Scenario: "hello", Inputs: bad}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAnUploadNeedsALibraryAndAName(t *testing.T) {
	s, _ := serve(t)
	if rec := post(t, s.Handler(), "/api/inputs?name=agent", "x"); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("no library: %d", rec.Code)
	}
	if v := decode[inputsView](t, get(t, s, "/api/inputs")); v.Library != "" || v.Items == nil {
		t.Errorf("no library lists %+v", v)
	}
	s, _ = withLibrary(t)
	if rec := post(t, s.Handler(), "/api/inputs?name=../x", "x"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad name: %d", rec.Code)
	}
	if rec := post(t, s.Handler(), "/api/inputs?name=agent", "x"); rec.Code != http.StatusCreated {
		t.Errorf("upload with no filename: %d %s", rec.Code, rec.Body)
	}
}
