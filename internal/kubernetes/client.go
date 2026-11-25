// Package kubernetes connects to the apiserver and watches cryo's objects: the clientset with its
// transport retries, the label keys, and the informers that replace raw watches.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"os"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Client holds the clientset and the REST config other clients (the dynamic client) are built from.
type Client struct {
	ClientSet  *kubernetes.Clientset
	RestConfig *rest.Config
}

// ClientOptions configures a Client.
type ClientOptions struct {
	// KubeconfigPath is the kubeconfig to use; empty tries ~/.kube/config, then the in-cluster config.
	KubeconfigPath string
}

// NewClient builds the clientset; apiserver requests that fail at the transport level are retried, and
// every request made for a unit of work is recorded on its wide event.
func NewClient(options *ClientOptions) (*Client, error) {
	if options == nil {
		return nil, errors.New("kubernetes client: options are required")
	}
	config, err := restConfig(options.KubeconfigPath)
	if err != nil {
		return nil, err
	}
	config.Wrap(newRetryTransport)
	config.Wrap(newRecordTransport) // outermost: a recorded duration includes the retries
	clientSet, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create clientset: %w", err)
	}
	return &Client{ClientSet: clientSet, RestConfig: config}, nil
}

// restConfig loads the kubeconfig at path, else ~/.kube/config when it exists, else the in-cluster
// config, else client-go's default loading rules.
func restConfig(path string) (*rest.Config, error) {
	if path == "" {
		if _, err := os.Stat(clientcmd.RecommendedHomeFile); err == nil {
			path = clientcmd.RecommendedHomeFile
		}
	}
	if path != "" {
		config, err := clientcmd.BuildConfigFromFlags("", path)
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig %s: %w", path, err)
		}
		return config, nil
	}
	config, inClusterError := rest.InClusterConfig()
	if inClusterError == nil {
		return config, nil
	}
	config, err := clientcmd.BuildConfigFromFlags("", "")
	if err != nil {
		return nil, errors.Join(fmt.Errorf("load in-cluster config: %w", inClusterError), err)
	}
	return config, nil
}

// Ping asks the apiserver for its version: a cheap call that every client may make, for the readiness
// probe.
func (c *Client) Ping(ctx context.Context) error {
	return c.ClientSet.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Error()
}
