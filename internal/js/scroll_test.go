package js_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// feedTransport serves /items?page=N as a short list after a delay, so each load
// an infinite list makes is a request in flight the settle has to wait for.
type feedTransport struct{}

func (feedTransport) Do(_ context.Context, _, raw string, _ map[string]string, _ []byte) (*js.Response, error) {
	time.Sleep(20 * time.Millisecond)
	u, _ := url.Parse(raw)
	p := u.Query().Get("page")
	return &js.Response{Status: 200, Headers: map[string]string{"Content-Type": "text/plain"}, Body: []byte("item " + p + "a,item " + p + "b"), FinalURL: raw}, nil
}

// infiniteFeed loads the next page when a scroll brings the end of the list
// into view, judged the way pages judge it (with zero geometry the check
// holds, so the scroll event is what matters). target is the scroller.
func infiniteFeed(target, check string) string {
	return `<html><body><ul id="feed"></ul><div id="y"></div>
	<script>
	  var feed = document.getElementById('feed'), page = 0, loading = false;
	  function load() {
	    if (loading) return;
	    loading = true; page++;
	    fetch('/items?page=' + page).then(function (r) { return r.text(); }).then(function (t) {
	      t.split(',').forEach(function (s) { var li = document.createElement('li'); li.textContent = s; feed.appendChild(li); });
	      loading = false;
	    });
	  }
	  load();
	  ` + target + `.addEventListener('scroll', function () {
	    document.getElementById('y').textContent = 'y=' + (window.scrollY) + ' top=' + feed.scrollTop;
	    if (` + check + `) load();
	  });
	</script></body></html>`
}

func scrollTimes(t *testing.T, lc js.LiveContext, selector string, times int) js.DispatchResult {
	t.Helper()
	res, err := lc.Dispatch(context.Background(), js.Action{Selector: selector, Type: "scroll", Times: times})
	if err != nil {
		t.Fatalf("scroll: %v", err)
	}
	return res
}

func TestScrollLoadsNextPageOnWindowScroll(t *testing.T) {
	lc, cleanup := openContextWith(t, infiniteFeed("window", "window.innerHeight + window.scrollY >= document.body.offsetHeight - 200"), 2*time.Second, feedTransport{})
	defer cleanup()
	if out := snapshot(t, lc); !strings.Contains(out, "item 1b") || strings.Contains(out, "item 2a") {
		t.Fatalf("first page:\n%s", out)
	}
	res := scrollTimes(t, lc, "", 1)
	if !res.Matched || res.Scrolled != 1 || res.ActionErr != "" {
		t.Fatalf("result = %+v", res)
	}
	out := snapshot(t, lc)
	if !strings.Contains(out, "item 2b") || strings.Contains(out, "item 3a") {
		t.Errorf("one scroll should load one page:\n%s", out)
	}
	if !strings.Contains(out, "y=720 top=0") {
		t.Errorf("scrollY not advanced by one viewport:\n%s", out)
	}
}

// times: each step settles, so the page a step loads is in before the next
// step's scroll (a list that ignores scrolls while loading still gets every one).
func TestScrollTimesLoadsSeveralPages(t *testing.T) {
	lc, cleanup := openContextWith(t, infiniteFeed("window", "true"), 2*time.Second, feedTransport{})
	defer cleanup()
	res := scrollTimes(t, lc, "", 3)
	if !res.Matched || res.Scrolled != 3 {
		t.Fatalf("result = %+v", res)
	}
	out := snapshot(t, lc)
	for _, want := range []string{"item 2a", "item 3a", "item 4b", "y=2160"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q after three scrolls:\n%s", want, out)
		}
	}
	if strings.Contains(out, "item 5a") {
		t.Errorf("more pages than scrolls:\n%s", out)
	}
}

func TestScrollContainer(t *testing.T) {
	lc, cleanup := openContextWith(t, infiniteFeed("feed", "feed.scrollTop + feed.clientHeight >= feed.scrollHeight - 50"), 2*time.Second, feedTransport{})
	defer cleanup()
	res := scrollTimes(t, lc, "#feed", 2)
	if !res.Matched || res.Scrolled != 2 {
		t.Fatalf("result = %+v", res)
	}
	out := snapshot(t, lc)
	if !strings.Contains(out, "item 3b") || !strings.Contains(out, "y=0 top=1440") {
		t.Errorf("container scroll did not load or advance:\n%s", out)
	}
	// A missing container matches nothing.
	if res := scrollTimes(t, lc, "#nope", 1); res.Matched || res.Scrolled != 0 {
		t.Errorf("missing selector = %+v", res)
	}
}

// A scroll step turns the wheel first. Listeners on window/document/<body> are
// passive by default, so their preventDefault cannot stop the scroll; a
// container's own listener is not, and cancelling it stops the step.
func TestScrollWheelPassiveRules(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><div id="box"></div><div id="free"></div><div id="log"></div>
	<script>
	  var log = document.getElementById('log');
	  function note(s) { log.textContent += s + ';'; }
	  window.addEventListener('wheel', function (e) { e.preventDefault(); note('wwheel ' + e.deltaY + ' ' + (e instanceof WheelEvent)); });
	  window.addEventListener('scroll', function () { note('wscroll'); });
	  var box = document.getElementById('box');
	  box.addEventListener('wheel', function (e) { e.preventDefault(); note('boxwheel'); });
	  box.addEventListener('scroll', function () { note('boxscroll'); });
	  var free = document.getElementById('free');
	  free.addEventListener('wheel', function (e) { e.preventDefault(); }, { passive: true });
	  free.addEventListener('scroll', function () { note('freescroll ' + free.scrollTop); });
	</script></body></html>`, 2*time.Second)
	defer cleanup()
	if res := scrollTimes(t, lc, "", 1); res.Scrolled != 1 {
		t.Errorf("a passive window listener blocked the scroll: %+v", res)
	}
	if res := scrollTimes(t, lc, "#box", 1); res.Scrolled != 0 || !res.Matched {
		t.Errorf("a cancelled container wheel still scrolled: %+v", res)
	}
	if res := scrollTimes(t, lc, "#free", 1); res.Scrolled != 1 {
		t.Errorf("a passive container listener blocked the scroll: %+v", res)
	}
	// The wheel bubbles (window hears each one); a container's scroll does not.
	want := `<div id="log">wwheel 720 true;wscroll;boxwheel;wwheel 720 true;wwheel 720 true;freescroll 720;</div>`
	if out := snapshot(t, lc); !strings.Contains(out, want) {
		t.Errorf("want %s in:\n%s", want, out)
	}
}

// A script's scroll moves the position at once and reports it as one scroll
// event in the next frame, however many times it scrolled before then.
func TestProgrammaticScroll(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><div id="box"></div><div id="out"></div><button id="go"></button>
	<script>
	  var out = document.getElementById('out'), box = document.getElementById('box');
	  var events = 0, boxEvents = 0;
	  window.addEventListener('scroll', function () { events++; });
	  box.addEventListener('scroll', function () { boxEvents++; });
	  document.getElementById('go').addEventListener('click', function () {
	    window.scrollTo(0, 500);
	    window.scrollBy({ top: 20 });
	    var sync = events;
	    box.scrollTop = 100; box.scrollBy(0, 5); box.scrollLeft = -3;
	    setTimeout(function () {
	      out.textContent = [window.scrollY, window.pageYOffset, document.documentElement.scrollTop,
	        sync, events, box.scrollTop, box.scrollLeft, boxEvents].join(',');
	    }, 50);
	  });
	  window.scrollTo(0, 0); // no move, no event
	</script></body></html>`, 2*time.Second)
	defer cleanup()
	if !dispatch(t, lc, "#go", "click") {
		t.Fatal("no #go")
	}
	if out := snapshot(t, lc); !strings.Contains(out, `<div id="out">520,520,520,0,1,105,0,1</div>`) {
		t.Errorf("programmatic scroll:\n%s", out)
	}
}

// A page that scrolls on every scroll event animates forever, like a
// requestAnimationFrame loop; it must not hold the settle to its budget.
func TestScrollLoopDoesNotPinSettle(t *testing.T) {
	lc, cleanup := openContext(t, `<html><body><script>
	  window.addEventListener('scroll', function () { window.scrollBy(0, 1); });
	</script></body></html>`, 3*time.Second)
	defer cleanup()
	start := time.Now()
	if res := scrollTimes(t, lc, "", 1); res.Scrolled != 1 {
		t.Fatalf("result = %+v", res)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("settle held for %v by a scroll loop", d)
	}
}

// An infinite list watched by an IntersectionObserver sentinel: each scroll
// step reports the sentinel leaving view and coming back, so the observer's
// callback loads the next page.
func TestScrollRenotifiesIntersectionObservers(t *testing.T) {
	lc, cleanup := openContextWith(t, `<html><body><ul id="feed"></ul><div id="sentinel"></div><div id="log"></div>
	<script>
	  var feed = document.getElementById('feed'), page = 0, log = document.getElementById('log');
	  var io = new IntersectionObserver(function (entries) {
	    entries.forEach(function (e) {
	      log.textContent += (e.isIntersecting ? 'in' : 'out') + ';';
	      if (!e.isIntersecting) return;
	      page++;
	      fetch('/items?page=' + page).then(function (r) { return r.text(); }).then(function (t) {
	        var li = document.createElement('li'); li.textContent = t; feed.appendChild(li);
	        if (page === 3) io.disconnect();
	      });
	    });
	  });
	  io.observe(document.getElementById('sentinel'));
	  var other = new IntersectionObserver(function () { log.textContent += 'other;'; });
	  other.observe(document.getElementById('feed'));
	  other.unobserve(document.getElementById('feed'));
	</script></body></html>`, 2*time.Second, feedTransport{})
	defer cleanup()
	scrollTimes(t, lc, "", 3)
	out := snapshot(t, lc)
	for _, want := range []string{"item 1a", "item 2a", "item 3a"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "item 4a") {
		t.Errorf("a disconnected observer was notified:\n%s", out)
	}
	if !strings.Contains(out, `<div id="log">in;out;in;out;in;</div>`) {
		t.Errorf("observer notifications:\n%s", out)
	}
}
