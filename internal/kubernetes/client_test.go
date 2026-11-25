package kubernetes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestPingAsksTheAPIServerForItsVersion(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		apiserver := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/version" {
				t.Errorf("path = %s, want /version", request.URL.Path)
			}
			writer.WriteHeader(status)
			_, _ = writer.Write([]byte(`{"gitVersion":"v1.35.0"}`)) // a failed write fails the client's check the test asserts
		}))
		clientSet, err := kubernetes.NewForConfig(&rest.Config{Host: apiserver.URL})
		if err != nil {
			t.Fatalf("NewForConfig: %v", err)
		}

		err = (&Client{ClientSet: clientSet}).Ping(context.Background())
		apiserver.Close()
		if (err == nil) != (status == http.StatusOK) {
			t.Fatalf("apiserver status %d: Ping error = %v", status, err)
		}
	}
}
