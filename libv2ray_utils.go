package libv2ray

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	corenet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/serial"
	core "github.com/xtls/xray-core/core"
	corestats "github.com/xtls/xray-core/features/stats"
	coreserial "github.com/xtls/xray-core/infra/conf/serial"
)

const (
	delayTestTimeout       = 5 * time.Second
	delayTLSHandshakeLimit = 4 * time.Second
	delayResponseLimit     = 4 * time.Second
)

// QueryAllOutboundTrafficStats retrieves and resets all outbound traffic counters.
// Returns a single-line text in format: tag,direction,value;tag,direction,value;
// Returns an empty string if the stats manager is not initialized or no counters exist.
func (x *CoreController) QueryAllOutboundTrafficStats() string {
	if x.statsManager == nil {
		return ""
	}

	var b strings.Builder

	x.statsManager.VisitCounters(func(name string, counter corestats.Counter) bool {
		parts := strings.Split(name, ">>>")
		if len(parts) != 4 || parts[0] != "outbound" || parts[2] != "traffic" {
			return true
		}

		tag := parts[1]
		direct := parts[3]
		value := counter.Set(0)
		if value <= 0 {
			return true
		}

		b.WriteString(tag)
		b.WriteByte(',')
		b.WriteString(direct)
		b.WriteByte(',')
		b.WriteString(strconv.FormatInt(value, 10))
		b.WriteByte(';')
		return true
	})
	return b.String()
}

// CancelMeasureDelay aborts every in-flight MeasureDelay request immediately.
func (x *CoreController) CancelMeasureDelay() {
	x.delayMutex.Lock()
	cancels := make([]context.CancelFunc, 0, len(x.delayCancels))
	for id, cancel := range x.delayCancels {
		cancels = append(cancels, cancel)
		delete(x.delayCancels, id)
	}
	x.delayMutex.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

func (x *CoreController) newDelayContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	x.delayMutex.Lock()
	if x.delayCancels == nil {
		x.delayCancels = make(map[uint64]context.CancelFunc)
	}
	x.delaySeq++
	id := x.delaySeq
	x.delayCancels[id] = cancel
	x.delayMutex.Unlock()

	return ctx, func() {
		x.delayMutex.Lock()
		delete(x.delayCancels, id)
		x.delayMutex.Unlock()
		cancel()
	}
}

// MeasureDelay measures network latency to a specified URL through the current core instance.
// Cancels any superseded probe and bounds the measurement to delayTestTimeout.
func (x *CoreController) MeasureDelay(url string) (int64, error) {
	x.coreMutex.Lock()
	running := x.IsRunning
	inst := x.coreInstance
	x.coreMutex.Unlock()
	if !running || inst == nil {
		return -1, errors.New("core instance is nil")
	}

	x.CancelMeasureDelay()
	ctx, cancel := x.newDelayContext(delayTestTimeout)
	defer cancel()

	return measureInstDelay(ctx, inst, url)
}

// MeasureOutboundDelay measures the outbound delay for a given configuration and URL
func MeasureOutboundDelay(ConfigureFileContent string, url string) (int64, error) {
	config, err := coreserial.LoadJSONConfig(strings.NewReader(ConfigureFileContent))
	if err != nil {
		return -1, fmt.Errorf("config load error: %w", err)
	}

	config.Inbound = nil
	var essentialApp []*serial.TypedMessage
	for _, app := range config.App {
		if app.Type == "xray.app.proxyman.OutboundConfig" ||
			app.Type == "xray.app.dispatcher.Config" ||
			app.Type == "xray.app.log.Config" {
			essentialApp = append(essentialApp, app)
		}
	}
	config.App = essentialApp

	inst, err := core.New(config)
	if err != nil {
		return -1, fmt.Errorf("instance creation failed: %w", err)
	}

	if err := inst.Start(); err != nil {
		return -1, fmt.Errorf("startup failed: %w", err)
	}
	defer inst.Close()

	ctx, cancel := context.WithTimeout(context.Background(), delayTestTimeout)
	defer cancel()
	return measureInstDelay(ctx, inst, url)
}

func newDelayTestTransport(inst *core.Instance) *http.Transport {
	return &http.Transport{
		TLSHandshakeTimeout:   delayTLSHandshakeLimit,
		ResponseHeaderTimeout: delayResponseLimit,
		// The first sample establishes the tunnel; the second measures a healthy
		// reused tunnel, matching v2rayNG's established latency semantics.
		DisableKeepAlives: false,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dest, err := corenet.ParseDestination(fmt.Sprintf("%s:%s", network, addr))
			if err != nil {
				return nil, err
			}
			conn, err := core.Dial(ctx, inst, dest)
			if err != nil {
				return nil, err
			}
			return &delayTestConn{Conn: conn}, nil
		},
	}
}

// delayTestConn fixes the byte count reported by Xray's in-memory pipe when
// a stale tunnel is closed. No bytes reach the proxy in this case, so returning
// zero lets net/http safely retry the replayable delay-test GET on a new tunnel.
type delayTestConn struct {
	net.Conn
}

func (c *delayTestConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err != nil && errors.Is(err, io.ErrClosedPipe) {
		return 0, err
	}
	return n, err
}

func drainAndCloseResponseBody(resp *http.Response) error {
	if resp == nil || resp.Body == nil {
		return nil
	}

	_, readErr := io.Copy(io.Discard, resp.Body)
	closeErr := resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("failed to read response body: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close response body: %w", closeErr)
	}
	return nil
}

func isDelayTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// measureInstDelay measures the delay for an instance to a given URL
func measureInstDelay(ctx context.Context, inst *core.Instance, url string) (int64, error) {
	if inst == nil {
		return -1, errors.New("core instance is nil")
	}

	tr := newDelayTestTransport(inst)
	defer tr.CloseIdleConnections()
	stopIdle := context.AfterFunc(ctx, tr.CloseIdleConnections)
	defer stopIdle()

	client := &http.Client{
		Transport: tr,
		Timeout:   delayTestTimeout,
	}

	return measureDelayWithClient(ctx, client, url)
}

func measureDelayWithClient(ctx context.Context, client *http.Client, url string) (int64, error) {
	if url == "" {
		url = "https://www.google.com/generate_204"
	}

	var minDuration int64 = -1
	success := false
	var lastErr error

	const attempts = 2
	for i := 0; i < attempts; i++ {
		select {
		case <-ctx.Done():
			if !success {
				return -1, ctx.Err()
			}
			return minDuration, nil
		default:
		}

		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			lastErr = fmt.Errorf("failed to create HTTP request: %w", err)
			continue
		}

		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			// Do not burn a second timeout window when the tunnel is unreachable or cancelled.
			if ctx.Err() != nil || isDelayTimeout(err) {
				break
			}
			continue
		}

		// Fully consume and close every response before reusing the tunnel or
		// stopping the temporary Xray instance. This incorporates upstream's
		// request-lifecycle fix while retaining the private SOCKS retry wrapper.
		bodyErr := drainAndCloseResponseBody(resp)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
			if bodyErr != nil {
				lastErr = bodyErr
			} else {
				lastErr = fmt.Errorf("invalid status: %s", resp.Status)
			}
			continue
		}

		if bodyErr != nil {
			lastErr = bodyErr
			continue
		}

		duration := time.Since(start).Milliseconds()
		if !success || duration < minDuration {
			minDuration = duration
		}

		success = true
	}
	if !success {
		return -1, lastErr
	}
	return minDuration, nil
}
