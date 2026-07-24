package setup

import (
	"io/fs"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestSPAHandlerFallsBackToExportedTeamPlaceholder(t *testing.T) {
	var files fs.FS = fstest.MapFS{
		"index.html":              &fstest.MapFile{Data: []byte("root")},
		"teams/_/room/index.html": &fstest.MapFile{Data: []byte("team-room")},
		"teams/_/room/index.txt":  &fstest.MapFile{Data: []byte("team-rsc")},
	}
	handler := spaHandler{fs: files}

	pageRR := httptest.NewRecorder()
	handler.ServeHTTP(pageRR, httptest.NewRequest("GET", "/teams/team_real/room/", nil))
	if pageRR.Code != 200 || pageRR.Body.String() != "team-room" {
		t.Fatalf("page status=%d body=%q", pageRR.Code, pageRR.Body.String())
	}

	rscRR := httptest.NewRecorder()
	handler.ServeHTTP(rscRR, httptest.NewRequest("GET", "/teams/team_real/room/index.txt", nil))
	if rscRR.Code != 200 || rscRR.Body.String() != "team-rsc" {
		t.Fatalf("rsc status=%d body=%q", rscRR.Code, rscRR.Body.String())
	}
}
