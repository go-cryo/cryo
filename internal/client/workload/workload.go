// Package workload runs the Kubernetes side of a backup: the worker Job, staging PVCs and the
// VolumeSnapshot lifecycle. It decides nothing about what a backup needs; the caller passes that in.
package workload

import (
	"errors"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

var volumeSnapshotResource = schema.GroupVersionResource{
	Group:    "snapshot.storage.k8s.io",
	Version:  "v1",
	Resource: "volumesnapshots",
}

// Defaults of the poll intervals and the snapshot timeout.
const (
	defaultJobPollInterval      = 10 * time.Second
	defaultSnapshotPollInterval = 5 * time.Second
	defaultSnapshotTimeout      = 10 * time.Minute
)

// Options configures a Client.
type Options struct {
	ClientSet            kubernetes.Interface // required
	DynamicClient        dynamic.Interface    // required, for VolumeSnapshots
	JobPollInterval      time.Duration        // between polls of a worker Job; default 10 s
	SnapshotPollInterval time.Duration        // between polls of a VolumeSnapshot; default 5 s
	SnapshotTimeout      time.Duration        // until a VolumeSnapshot must be ready; default 10 min
}

// Client creates and watches the Kubernetes objects of backup runs.
type Client struct {
	clientSet            kubernetes.Interface
	dynamicClient        dynamic.Interface
	jobPollInterval      time.Duration
	snapshotPollInterval time.Duration
	snapshotTimeout      time.Duration
}

// New builds a client from options.
func New(options *Options) (*Client, error) {
	if options == nil || options.ClientSet == nil || options.DynamicClient == nil {
		return nil, errors.New("workload client: ClientSet and DynamicClient are required")
	}
	client := &Client{
		clientSet:            options.ClientSet,
		dynamicClient:        options.DynamicClient,
		jobPollInterval:      options.JobPollInterval,
		snapshotPollInterval: options.SnapshotPollInterval,
		snapshotTimeout:      options.SnapshotTimeout,
	}
	if client.jobPollInterval <= 0 {
		client.jobPollInterval = defaultJobPollInterval
	}
	if client.snapshotPollInterval <= 0 {
		client.snapshotPollInterval = defaultSnapshotPollInterval
	}
	if client.snapshotTimeout <= 0 {
		client.snapshotTimeout = defaultSnapshotTimeout
	}
	return client, nil
}
