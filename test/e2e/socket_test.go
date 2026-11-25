//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/govengers/livewire"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/go-cryo/cryo/internal/model"
)

// socketFrame is a response (ID set) or a push (Subscription set) as the engine sends them.
type socketFrame struct {
	livewire.ResponseFrame
	Push     string            `json:"sub"`
	Sequence int64             `json:"seq"`
	Kind     livewire.PushKind `json:"kind"`
}

// dialSocket opens the livewire socket with client's session cookies and the page's own origin.
func dialSocket(tb testing.TB, client *http.Client, baseURL string) *websocket.Conn {
	tb.Helper()
	header := http.Header{"Origin": {baseURL}}
	if client.Jar != nil {
		parsed, err := url.Parse(baseURL)
		if err != nil {
			tb.Fatalf("parsing %s: %v", baseURL, err)
		}
		for _, cookie := range client.Jar.Cookies(parsed) {
			header.Add("Cookie", cookie.String())
		}
	}
	address := "ws" + strings.TrimPrefix(baseURL, "http") + controller.BasePath + "/socket"
	connection, response, err := websocket.DefaultDialer.DialContext(tb.Context(), address, header)
	if err != nil {
		tb.Fatalf("dialing the socket: %v", err)
	}
	_ = response.Body.Close()                     // the upgrade answer has no body to read
	tb.Cleanup(func() { _ = connection.Close() }) // the test is over: a failed close changes nothing
	return connection
}

// subscribe opens a live read of target and returns the subscription the engine named.
func subscribe(tb testing.TB, connection *websocket.Conn, target string, parameters map[string]string) string {
	tb.Helper()
	request := livewire.RequestFrame{ID: "subscribe-" + target, Operation: livewire.OperationSubscribe, Target: target, Parameters: parameters}
	if err := connection.WriteJSON(request); err != nil {
		tb.Fatalf("subscribing to %s: %v", target, err)
	}
	for {
		frame := readFrame(tb, connection, 10*time.Second)
		if frame.ID != request.ID {
			continue
		}
		if !frame.OK {
			tb.Fatalf("subscribing to %s: status %d: %+v", target, frame.Status, frame.Error)
		}
		return frame.Subscription
	}
}

// waitForRunPushed reads the pushes of the backupRuns subscription until the run runName arrives with
// status Succeeded; a Failed run or timeout fails the test. No request is sent meanwhile.
func waitForRunPushed(tb testing.TB, connection *websocket.Conn, subscription, runName string, timeout time.Duration) {
	tb.Helper()
	deadline := time.Now().Add(timeout)
	for {
		frame := readFrame(tb, connection, time.Until(deadline))
		if frame.Push != subscription {
			continue
		}
		for _, run := range pushedRuns(tb, frame) {
			if run.Name != runName {
				continue
			}
			switch run.Status {
			case model.BackupRunStatusRunning:
			case model.BackupRunStatusSucceeded:
				return
			case model.BackupRunStatusFailed:
				tb.Fatalf("run %s failed: %s", run.Name, run.Message)
			}
		}
	}
}

// pushedRuns are the runs a snapshot or diff push of the backupRuns list carries.
func pushedRuns(tb testing.TB, frame socketFrame) []controller.BackupRunItem {
	tb.Helper()
	switch frame.Kind {
	case livewire.PushSnapshot:
		var list livewire.ListResponse[controller.BackupRunItem]
		if err := json.Unmarshal(frame.Payload, &list); err != nil {
			tb.Fatalf("decoding a snapshot push: %v", err)
		}
		return list.Items
	case livewire.PushListChange:
		var change livewire.ListChange
		if err := json.Unmarshal(frame.Payload, &change); err != nil {
			tb.Fatalf("decoding a diff push: %v", err)
		}
		runs := make([]controller.BackupRunItem, 0, len(change.Upserts))
		for _, upsert := range change.Upserts {
			var run controller.BackupRunItem
			if err := json.Unmarshal(upsert, &run); err != nil {
				tb.Fatalf("decoding an upserted run: %v", err)
			}
			runs = append(runs, run)
		}
		return runs
	case livewire.PushError:
		tb.Fatalf("the subscription ended: %s", frame.Payload)
	case livewire.PushReplace: // object reads only, a list never sends it
	}
	return nil
}

func readFrame(tb testing.TB, connection *websocket.Conn, timeout time.Duration) socketFrame {
	tb.Helper()
	if err := connection.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		tb.Fatalf("setting the read deadline: %v", err)
	}
	var frame socketFrame
	if err := connection.ReadJSON(&frame); err != nil {
		tb.Fatalf("reading a socket frame: %v", err)
	}
	return frame
}
