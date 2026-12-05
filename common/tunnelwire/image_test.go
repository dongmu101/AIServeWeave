package tunnelwire_test

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"

	"google.golang.org/protobuf/proto"
)

var (
	imagePNG  = append([]byte("\x89PNG\r\n\x1a\n"), "png"...)
	imageJPEG = append([]byte("\xff\xd8\xff"), "jpeg"...)
)

func wantImageProtocolError(t *testing.T, err error) {
	t.Helper()
	var rtErr *runtime.RuntimeError
	if !errors.As(err, &rtErr) || rtErr.Code != runtime.ErrorProtocol {
		t.Fatalf("error=%v, want ErrorProtocol", err)
	}
}

// TestImageRequestRoundTrip carries the size hint and the reference images
// across the tunnel in order and unchanged.
func TestImageRequestRoundTrip(t *testing.T) {
	for _, req := range []runtime.ImageRequest{
		{Model: "codex-image", Prompt: "a fox"},
		{Model: "codex-image", Prompt: "a fox like these", TenantID: "tenant", KeyID: "key", Size: "1536x1024",
			Images: []runtime.ImageInput{{ContentType: "image/jpeg", Data: imageJPEG}, {ContentType: "image/png", Data: imagePNG}}},
	} {
		b, err := tunnelwire.MarshalImageRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := tunnelwire.UnmarshalImageRequest(b)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, req) {
			t.Fatalf("round trip=%+v, want %+v", got, req)
		}
	}
}

// TestImageRequestRejectsOutOfBounds refuses a bad size or reference images
// on both sides of the tunnel.
func TestImageRequestRejectsOutOfBounds(t *testing.T) {
	tooMany := make([]runtime.ImageInput, runtime.MaxImageInputs+1)
	for i := range tooMany {
		tooMany[i] = runtime.ImageInput{ContentType: "image/png", Data: imagePNG}
	}
	big := append(append([]byte{}, imagePNG...), bytes.Repeat([]byte{0}, runtime.MaxImageInputBytes)...)
	for _, tc := range []struct {
		name   string
		size   string
		images []runtime.ImageInput
	}{
		{"bad size", "1024", nil},
		{"auto size", "auto", nil},
		{"size too large", "16385x16385", nil},
		{"too many images", "", tooMany},
		{"images too large", "", []runtime.ImageInput{{ContentType: "image/png", Data: big}}},
		{"empty image", "", []runtime.ImageInput{{ContentType: "image/png"}}},
		{"mislabelled image", "", []runtime.ImageInput{{ContentType: "image/jpeg", Data: imagePNG}}},
		{"unsupported image", "", []runtime.ImageInput{{ContentType: "image/bmp", Data: []byte("BM bitmap")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := runtime.ImageRequest{Model: "codex-image", Prompt: "a fox", Size: tc.size, Images: tc.images}
			_, err := tunnelwire.MarshalImageRequest(req)
			wantImageProtocolError(t, err)
			pb := &tunnelv1.ImageGenerateRequest{Model: req.Model, Prompt: req.Prompt, Size: req.Size}
			for _, image := range req.Images {
				pb.Images = append(pb.Images, &tunnelv1.ImageGenerateInput{ContentType: image.ContentType, Data: image.Data})
			}
			b, err := proto.Marshal(pb)
			if err != nil {
				t.Fatal(err)
			}
			_, err = tunnelwire.UnmarshalImageRequest(b)
			wantImageProtocolError(t, err)
		})
	}
}
