package hik

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

type fakePictureTransport struct {
	doc []byte
}

func (f *fakePictureTransport) Do(_ context.Context, method, path string, body []byte) ([]byte, error) {
	if path != "/ISAPI/Image/channels/1" {
		return nil, &isapi.HTTPStatusError{Method: method, Path: path, StatusCode: http.StatusNotFound}
	}
	if method == http.MethodPut {
		f.doc = append([]byte(nil), body...)
		return []byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`), nil
	}
	return append([]byte(nil), f.doc...), nil
}

func TestHikClientGetAndUpdateImageChannel(t *testing.T) {
	tr := &fakePictureTransport{
		doc: []byte(`<ImageChannel><Color><brightnessLevel>50</brightnessLevel><contrastLevel>50</contrastLevel><saturationLevel>50</saturationLevel><hueLevel>50</hueLevel></Color><Sharpness><SharpnessLevel>50</SharpnessLevel></Sharpness></ImageChannel>`),
	}
	c := NewWithClient(isapi.NewWithTransport(tr), nil)
	ctx := context.Background()

	img, err := c.GetImageChannel(ctx, 1)
	if err != nil {
		t.Fatalf("GetImageChannel: %v", err)
	}
	if img.Brightness != 50 || img.Sharpness != 50 {
		t.Fatalf("unexpected initial image config: %+v", img)
	}

	b := 22
	if err := c.UpdateImageChannel(ctx, 1, ImageUpdate{Brightness: &b}); err != nil {
		t.Fatalf("UpdateImageChannel: %v", err)
	}
	if !strings.Contains(string(tr.doc), "<brightnessLevel>22</brightnessLevel>") {
		t.Fatalf("document not updated: %s", tr.doc)
	}
}
