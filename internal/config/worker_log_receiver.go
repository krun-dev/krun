package config

import (
	"errors"
	"net"
	"strconv"

	kvalidation "k8s.io/apimachinery/pkg/util/validation"
)

// WorkerLogReceiverConfig connects serving runtimes to the internal log receiver.
// The ingest credential remains in a Kubernetes Secret, never in a ConfigMap.
type WorkerLogReceiverConfig struct {
	Address    string `json:"address"`
	SecretName string `json:"secret_name"`
}

func (c *WorkerLogReceiverConfig) validate() error {
	if c == nil {
		return nil
	}
	host, port, err := net.SplitHostPort(c.Address)
	if err != nil || len(kvalidation.IsDNS1123Subdomain(host)) != 0 {
		return errors.New("workers.worker_log_receiver.address must be an internal DNS name and port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("workers.worker_log_receiver.address has an invalid port")
	}
	if len(kvalidation.IsDNS1123Subdomain(c.SecretName)) != 0 {
		return errors.New("workers.worker_log_receiver.secret_name must be a Kubernetes Secret name")
	}
	return nil
}
