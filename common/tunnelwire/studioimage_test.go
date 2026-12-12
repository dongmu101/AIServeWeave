package tunnelwire_test

import (
	"bytes"
	"testing"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

func TestStudioImageFraming(t *testing.T) {
	im := []byte("\x89PNG\r\n\x1a\ninput")
	mask := []byte("\x89PNG\r\n\x1a\nmask")
	req := runtime.ImageRequest{Model: runtime.APIMartModel, Prompt: "edit", Studio: &runtime.StudioImageOptions{Mode: "mask"}, Images: []runtime.ImageInput{{ContentType: "image/png", Data: im}}, Mask: mask}
	header, err := tunnelwire.MarshalStudioImage(req)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Join([][]byte{im, mask}, nil)
	got, err := tunnelwire.ReadStudioImage(header, bytes.NewReader(body))
	if err != nil || !bytes.Equal(got.Mask, mask) || len(got.Images) != 1 || !bytes.Equal(got.Images[0].Data, im) {
		t.Fatal(got, err)
	}
	for _, bad := range [][]byte{nil, body[:len(body)-1], append(body, 0), make([]byte, len(body))} {
		if _, err := tunnelwire.ReadStudioImage(header, bytes.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid framing")
		}
	}
	req.Mask = nil
	if _, err := tunnelwire.MarshalStudioImage(req); err == nil {
		t.Fatal("missing mask")
	}
}
