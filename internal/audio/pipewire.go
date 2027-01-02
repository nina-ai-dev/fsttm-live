//go:build pipewire

package audio

// A PipeWire device (pipewire:TARGET): her microphone and her speaker as PipeWire's own streams, through libpipewire,
// with no program between (pw-record and pw-play change their options between versions: 0.3's have no --raw, 1.x's
// do; the stream's state, an error or the end of what was played, comes to her here, not as a program's death).
// Each stream runs on its own PipeWire thread loop and its sound passes a pipe, so that what reads or writes it is
// what reads parec's output or writes pacat's input. TARGET: a node's name (empty: the session manager's choice).
// The role (media.role) is Communication for her microphone and Assistant for her voice, as a car's policy routes
// them. Built with -tags pipewire and libpipewire-0.3 (pkg-config).

/*
#cgo pkg-config: libpipewire-0.3
#define _GNU_SOURCE
#include <pipewire/pipewire.h>
#include <spa/param/audio/format-utils.h>
#include <spa/utils/result.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdlib.h>
#include <sys/ioctl.h>
#include <string.h>
#include <unistd.h>

typedef struct flive_pw {
	struct pw_thread_loop *loop;
	struct pw_stream *stream;
	struct spa_hook listener;
	int fd;         // her microphone: the pipe's write end; her voice: its read end
	int capture;
	int stride;     // bytes of a frame of all channels
	int draining;   // her voice: its writer is done, what is queued plays out
	int buffering;  // her voice: gathering prebuf bytes before it sounds (at its start, and after the pipe ran dry)
	int prebuf;     // her voice: that many bytes (flive_pw_plan)
	int quantum;    // frames of a cycle she asked for (node.latency): a cycle's size where PipeWire does not say it
	volatile int underruns; // her voice: how often the pipe ran dry while she sounded
	volatile int state; // 0 opening, 1 streaming, 2 played out, -1 failed
	char err[160];
} flive_pw;

static void flive_pw_state_changed(void *data, enum pw_stream_state old, enum pw_stream_state state, const char *error) {
	flive_pw *p = data;
	if (state == PW_STREAM_STATE_STREAMING) p->state = 1;
	if (state == PW_STREAM_STATE_ERROR || state == PW_STREAM_STATE_UNCONNECTED) {
		if (p->state != 2) {
			p->state = -1;
			snprintf(p->err, sizeof p->err, "%s", error ? error : pw_stream_state_as_string(state));
		}
		if (p->capture && p->fd >= 0) { close(p->fd); p->fd = -1; } // its reader sees the end
	}
	pw_thread_loop_signal(p->loop, false);
}

static void flive_pw_drained(void *data) {
	flive_pw *p = data;
	p->state = 2;
	pw_thread_loop_signal(p->loop, false);
}

// flive_pw_plan: one cycle of her voice. avail: the bytes in the pipe; hup: its writer is closed (all of it is there);
// want: the bytes the cycle asks. Returns the bytes to read now (0: the cycle is silence). She sounds only once prebuf
// bytes are there, at her start and after the pipe ran dry, as pacat's prebuf does: a cycle is never cut short while
// she speaks, what the pipe lacks is padded with silence and she gathers again (a short buffer is an underrun in the
// graph, and a gap in every cycle after it). With hup what is left plays at once.
static int flive_pw_plan(int *buffering, int avail, int hup, int want, int prebuf) {
	if (*buffering) {
		if (avail < prebuf && !hup) return 0;
		*buffering = 0;
	}
	if (avail >= want) return want;
	if (!hup) *buffering = 1;
	return avail;
}

static void flive_pw_process(void *data) {
	flive_pw *p = data;
	if (!p->capture && p->draining) return;
	struct pw_buffer *b = pw_stream_dequeue_buffer(p->stream);
	if (b == NULL) return;
	struct spa_data *d = &b->buffer->datas[0];
	if (d->data == NULL) { pw_stream_queue_buffer(p->stream, b); return; }
	if (p->capture) {
		uint32_t off = SPA_MIN(d->chunk->offset, d->maxsize);
		uint32_t n = SPA_MIN(d->chunk->size, d->maxsize - off);
		if (p->fd >= 0 && n > 0) {
			ssize_t w = write(p->fd, (uint8_t *)d->data + off, n); // never waits: a reader too slow loses frames
			(void)w;
		}
		pw_stream_queue_buffer(p->stream, b);
		return;
	}
	// a cycle: what the graph asks (b->requested, PipeWire 0.3.49 on), else the quantum she asked for; never the whole
	// buffer, which is larger than her pipe and would make every cycle look dry
	uint32_t want = (uint32_t)p->quantum * p->stride;
#if PW_CHECK_VERSION(0, 3, 49)
	if (b->requested > 0) want = b->requested * p->stride;
#endif
	if (want == 0 || want > d->maxsize) want = d->maxsize;
	want -= want % p->stride;
	uint8_t *dst = d->data;
	int avail = 0;
	if (ioctl(p->fd, FIONREAD, &avail) < 0) avail = 0;
	struct pollfd q = { .fd = p->fd, .events = POLLIN };
	int hup = poll(&q, 1, 0) > 0 && (q.revents & POLLHUP) != 0; // her writer closed: the reply is all here
	int was = p->buffering;
	uint32_t n = (uint32_t)flive_pw_plan(&p->buffering, avail, hup, (int)want, p->prebuf);
	if (!was && p->buffering) p->underruns++;
	n -= n % p->stride;
	uint32_t got = 0;
	while (got < n) {
		ssize_t r = read(p->fd, dst + got, n - got);
		if (r <= 0) break;
		got += r;
	}
	got -= got % p->stride;
	int eof = hup && avail <= (int)got; // nothing is left after this cycle
	if (!eof && got < want) { memset(dst + got, 0, want - got); got = want; } // a whole cycle: silence where none is
	d->chunk->offset = 0;
	d->chunk->stride = p->stride;
	d->chunk->size = got;
	pw_stream_queue_buffer(p->stream, b);
	if (eof) { p->draining = 1; pw_stream_flush(p->stream, true); }
}

static const struct pw_stream_events flive_pw_events = {
	PW_VERSION_STREAM_EVENTS,
	.state_changed = flive_pw_state_changed,
	.process = flive_pw_process,
	.drained = flive_pw_drained,
};

static void flive_pw_free(flive_pw *p) {
	if (p->loop) pw_thread_loop_stop(p->loop);
	if (p->stream) pw_stream_destroy(p->stream);
	if (p->loop) pw_thread_loop_destroy(p->loop);
	if (p->fd >= 0) close(p->fd);
	free(p);
}

// flive_pw_open: a stream of rate and channels, s16le, to or from target ("" : the session manager's choice). fd is
// the pipe's end this side owns from now on. Waits until it streams or fails, at most wait_ms. NULL: err says why.
static flive_pw *flive_pw_open(int capture, const char *target, const char *role, int rate, int channels, int quantum,
                             int fd, int wait_ms, char *err, int errlen) {
	static int inited = 0;
	if (!inited) { pw_init(NULL, NULL); inited = 1; }
	flive_pw *p = calloc(1, sizeof *p);
	p->fd = fd;
	p->capture = capture;
	p->stride = 2 * channels;
	p->quantum = quantum;
	fcntl(fd, F_SETFL, fcntl(fd, F_GETFL) | O_NONBLOCK);
	if (!capture) {
		// 60 ms gathered before she sounds (pacat's --latency-msec=60), at most half the pipe: a pipe keeps what is
		// left of a page partly read where it is, and its writer cannot add to that page, so only the pages beyond it
		// are sure to fill (a one-page pipe, partly read, held 2112 bytes and her writer waited for room for good)
		int pipe = fcntl(fd, F_GETPIPE_SZ);
		p->prebuf = rate * p->stride * 60 / 1000;
		if (pipe > 0 && p->prebuf > pipe / 2) p->prebuf = pipe / 2;
		p->prebuf -= p->prebuf % p->stride;
		p->buffering = 1;
	}
	p->loop = pw_thread_loop_new(capture ? "fsttm-live-mic" : "fsttm-live-voice", NULL);
	if (p->loop == NULL || pw_thread_loop_start(p->loop) < 0) {
		snprintf(err, errlen, "pipewire: no thread loop");
		flive_pw_free(p);
		return NULL;
	}
	struct pw_properties *props = pw_properties_new(PW_KEY_MEDIA_TYPE, "Audio",
		PW_KEY_MEDIA_CATEGORY, capture ? "Capture" : "Playback", PW_KEY_MEDIA_ROLE, role,
		PW_KEY_APP_NAME, "fsttm-live", PW_KEY_NODE_NAME, capture ? "fsttm-live-mic" : "fsttm-live-voice", NULL);
	pw_properties_setf(props, PW_KEY_NODE_LATENCY, "%d/%d", quantum, rate);
	if (target && *target) {
		pw_properties_set(props, "target.object", target); // PipeWire 0.3.64 and later
		pw_properties_set(props, "node.target", target);   // before
		// that node or none: never another microphone than the one named (WirePlumber honours it; 0.3's media session
		// does not, and links to its default)
		pw_properties_set(props, "node.dont-fallback", "true");
	}
	pw_thread_loop_lock(p->loop);
	p->stream = pw_stream_new_simple(pw_thread_loop_get_loop(p->loop), capture ? "her microphone" : "her voice", props,
		&flive_pw_events, p);
	if (p->stream == NULL) {
		pw_thread_loop_unlock(p->loop);
		snprintf(err, errlen, "pipewire: no stream (is PipeWire running?)");
		flive_pw_free(p);
		return NULL;
	}
	uint8_t buf[1024];
	struct spa_pod_builder bld = SPA_POD_BUILDER_INIT(buf, sizeof buf);
	struct spa_audio_info_raw info = { .format = SPA_AUDIO_FORMAT_S16_LE, .rate = rate, .channels = channels };
	if (channels == 1) info.position[0] = SPA_AUDIO_CHANNEL_MONO;
	else if (channels == 2) { info.position[0] = SPA_AUDIO_CHANNEL_FL; info.position[1] = SPA_AUDIO_CHANNEL_FR; }
	else for (int i = 0; i < channels && i < SPA_AUDIO_MAX_CHANNELS; i++) info.position[i] = SPA_AUDIO_CHANNEL_AUX0 + i;
	const struct spa_pod *params[1] = { spa_format_audio_raw_build(&bld, SPA_PARAM_EnumFormat, &info) };
	int res = pw_stream_connect(p->stream, capture ? PW_DIRECTION_INPUT : PW_DIRECTION_OUTPUT, PW_ID_ANY,
		PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS | PW_STREAM_FLAG_RT_PROCESS, params, 1);
	if (res < 0) {
		pw_thread_loop_unlock(p->loop);
		snprintf(err, errlen, "pipewire: connect: %s", spa_strerror(res));
		flive_pw_free(p);
		return NULL;
	}
	struct timespec until;
	pw_thread_loop_get_time(p->loop, &until, (int64_t)wait_ms * SPA_NSEC_PER_MSEC);
	while (p->state == 0 && pw_thread_loop_timed_wait_full(p->loop, &until) == 0) {}
	int state = p->state;
	pw_thread_loop_unlock(p->loop);
	if (state != 1) {
		snprintf(err, errlen, "pipewire: %s", state < 0 ? p->err : "no stream within the wait (no such node?)");
		flive_pw_free(p);
		return NULL;
	}
	return p;
}

// flive_pw_drain: her voice: waits until what was written has played (its writer closed), at most wait_ms. Its state:
// 2 played out, -1 failed, 1 still playing.
static int flive_pw_drain(flive_pw *p, int wait_ms) {
	struct timespec until;
	pw_thread_loop_lock(p->loop);
	pw_thread_loop_get_time(p->loop, &until, (int64_t)wait_ms * SPA_NSEC_PER_MSEC);
	while (p->state == 1 && pw_thread_loop_timed_wait_full(p->loop, &until) == 0) {}
	int state = p->state;
	pw_thread_loop_unlock(p->loop);
	return state;
}

static void flive_pw_close(flive_pw *p) { flive_pw_free(p); }
*/
import "C"

import (
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// pwOpenWait: how long a stream may take to start streaming before it is given up (a node that is not there).
const pwOpenWait = 3000

type pwStream struct {
	mu sync.Mutex
	p  *C.flive_pw
}

func (s *pwStream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.p != nil {
		C.flive_pw_close(s.p)
		s.p = nil
	}
}

func pwOpen(capture bool, target, role string, rate, channels, quantum int, fd int) (*pwStream, error) {
	ct, cr := C.CString(target), C.CString(role)
	defer C.free(unsafe.Pointer(ct))
	defer C.free(unsafe.Pointer(cr))
	var errbuf [200]C.char
	c := C.int(0)
	if capture {
		c = 1
	}
	p := C.flive_pw_open(c, ct, cr, C.int(rate), C.int(channels), C.int(quantum), C.int(fd), pwOpenWait, &errbuf[0], C.int(len(errbuf)))
	if p == nil {
		return nil, errors.New(C.GoString(&errbuf[0]))
	}
	return &pwStream{p: p}, nil
}

// pwRecorder: her microphone from a PipeWire node; Read as parec's output, Close ends the stream.
type pwRecorder struct {
	r *os.File
	s *pwStream
}

func (r *pwRecorder) Read(b []byte) (int, error) { return r.r.Read(b) }
func (r *pwRecorder) Close() error               { r.s.close(); return r.r.Close() }

// micPipe: the pipe her microphone's sound passes. Its read end does not block, so os.NewFile gives it to Go's poller and
// her reader sleeps there. A blocking one holds a thread and its processor in read() for the 21 ms between two cycles, and
// the Go runtime's monitor looks at a processor held so every 20 us, then ever less often: 60 wakes for each cycle, 2850 a
// second on a car's Pi at rest (2 January 2027).
func micPipe() (r *os.File, w int, err error) {
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC|syscall.O_NONBLOCK); err != nil {
		return nil, -1, err
	}
	return os.NewFile(uintptr(fds[0]), "pipewire-mic"), fds[1], nil
}

func pwRecord(target string, rate, channels int) (io.ReadCloser, error) {
	r, w, err := micPipe()
	if err != nil {
		return nil, err
	}
	s, err := pwOpen(true, target, "Communication", rate, channels, rate/50, w) // 20 ms
	if err != nil {
		r.Close() // w is closed: the stream owned it (flive_pw_open)
		return nil, err
	}
	return &pwRecorder{r: r, s: s}, nil
}

// errNotPlayed: her voice's stream ended before PipeWire said that all of it had played (a cut, a failure, the wait)
var errNotPlayed = errors.New("pipewire: her voice ended before it had played out")

// pwPlayer: her voice to a PipeWire node; Write as pacat's input (a small pipe: what is written plays within ~170 ms),
// Close lets what was written play out, Kill ends it now (also while Close waits: the stream goes, and so the wait).
type pwPlayer struct {
	w      *os.File
	s      *pwStream
	closed sync.Once
}

func (p *pwPlayer) Write(b []byte) (int, error) { return p.w.Write(b) }

// Close: the end of the reply: what was written plays out (at most 10 s), then the stream ends. nil: PipeWire said it
// had all played (drained); errNotPlayed: it did not.
func (p *pwPlayer) Close() error {
	p.closed.Do(func() { p.w.Close() })
	played := false
	for i := 0; i < 200; i++ {
		p.s.mu.Lock()
		state := C.int(-1)
		if p.s.p != nil {
			state = C.flive_pw_drain(p.s.p, 50)
		}
		p.s.mu.Unlock()
		if state != 1 {
			played = state == 2
			break
		}
	}
	p.s.close()
	if !played {
		return errNotPlayed
	}
	return nil
}

// Underruns: how often her pipe ran dry while she sounded (each time she gathered 60 ms again, in silence).
func (p *pwPlayer) Underruns() int {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.s.p == nil {
		return 0
	}
	return int(p.s.p.underruns)
}

// pwPlan: flive_pw_plan, one cycle of her voice (for its tests).
func pwPlan(buffering *bool, avail int, hup bool, want, prebuf int) int {
	b, h := C.int(0), C.int(0)
	if *buffering {
		b = 1
	}
	if hup {
		h = 1
	}
	n := C.flive_pw_plan(&b, C.int(avail), h, C.int(want), C.int(prebuf))
	*buffering = b != 0
	return int(n)
}

// Kill: cut: the stream ends now, what was queued unplayed.
func (p *pwPlayer) Kill() {
	p.s.close()
	p.closed.Do(func() { p.w.Close() })
}

func pwPlay(target string, rate int) (*pwPlayer, error) {
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_CLOEXEC); err != nil {
		return nil, err
	}
	unix.FcntlInt(uintptr(fds[1]), unix.F_SETPIPE_SZ, 8192)                // two pages: 60 ms always gathers (flive_pw_open)
	s, err := pwOpen(false, target, "Assistant", rate, 1, rate/25, fds[0]) // 40 ms
	if err != nil {
		syscall.Close(fds[0])
		syscall.Close(fds[1])
		return nil, err
	}
	return &pwPlayer{w: os.NewFile(uintptr(fds[1]), "pipewire-voice"), s: s}, nil
}

// PipeWireBuilt: this program can open a pipewire: device.
const PipeWireBuilt = true
