/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package scope

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/gophercloud/utils/v2/openstack/clientconfig"
)

// TestNewProviderClient_RequestTimeout checks that authenticating against an
// endpoint which accepts the request but never answers fails once the request
// timeout expires, instead of blocking the caller indefinitely.
func TestNewProviderClient_RequestTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	// Cleanups run in reverse order: unblock the handler before closing the server.
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	cloud := clientconfig.Cloud{
		AuthType: clientconfig.AuthV3ApplicationCredential,
		AuthInfo: &clientconfig.AuthInfo{
			AuthURL:                     server.URL + "/v3",
			ApplicationCredentialID:     "id",
			ApplicationCredentialSecret: "secret",
		},
	}

	const requestTimeout = 100 * time.Millisecond
	errCh := make(chan error, 1)
	go func() {
		_, _, _, err := NewProviderClient(cloud, "", nil, requestTimeout, logr.Discard())
		errCh <- err
	}()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected an error from an endpoint that never responds, got nil")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("NewProviderClient did not return within 10s using a %v request timeout", requestTimeout)
	}
}
