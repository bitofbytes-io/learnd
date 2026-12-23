package urlutil

import "testing"

func TestYouTubeVideoID(t *testing.T) {
	t.Parallel()
	const id = "TestVideo_1"
	const want = "https://www.youtube.com/watch?v=" + id
	for _, candidate := range []string{
		want,
		"http://www.YouTube.com/watch?feature=share&v=" + id + "&t=135#ignore",
		"https://youtube.com/watch?v=" + id,
		"https://m.youtube.com/watch?v=" + id,
		"https://music.youtube.com/watch?v=" + id,
		"https://youtu.be/" + id,
		"https://www.youtube.com/shorts/" + id + "?feature=share",
		"https://www.youtube.com/live/" + id,
		"https://www.youtube.com/embed/" + id,
	} {
		if got := YouTubeVideoID(candidate); got != id || YouTubeWatchURL(got) != want {
			t.Errorf("YouTubeVideoID(%q) = %q, want %q", candidate, got, id)
		}
	}
	for _, candidate := range []string{
		"https://www.youtube.com.example.com/watch?v=" + id,
		"https://example.test/?next=https://youtu.be/" + id,
		"https://www-youtube.com/watch?v=" + id,
		"https://youtu.be.example.com/" + id,
		"https://example.com@www.youtube.com/watch?v=" + id,
		"https://www.youtube.com:8443/watch?v=" + id,
		"file://www.youtube.com/watch?v=" + id,
		"//youtu.be/" + id,
		"https://www.youtube.com/watch?v=" + id + "&v=TestVideo_2",
		"https://www.youtube.com/channel/" + id,
		"https://www.youtube.com/results?v=" + id,
		"https://www.youtube.com/shorts/" + id + "/comments",
		"https://www.youtube.com/%2Fshorts/" + id,
		"https://youtu.be/" + id + "extra",
		"https://youtu.be/short",
		"https://youtu.be/TestVideo!1",
	} {
		if got := YouTubeVideoID(candidate); got != "" {
			t.Errorf("YouTubeVideoID(%q) = %q, want empty", candidate, got)
		}
	}
}
