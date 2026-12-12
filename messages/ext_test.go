package messages

import "testing"

func TestDownloadFileNameExt(t *testing.T) {
	for mt, want := range map[string]string{"image/jpeg": "x.jpg", "video/mp4": "x.mp4", "audio/ogg; codecs=opus": "x.ogg", "image/png": "x.png"} {
		if got := downloadFileName(Message{Id: "x", MimeType: mt}); got != want {
			t.Errorf("%s: got %s want %s", mt, got, want)
		}
	}
}
