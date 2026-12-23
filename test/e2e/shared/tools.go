//go:build tools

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

package shared

// The release notes tool runs `go list -m all`, which fails unless we require a
// real version of the utils module that cluster-api/test depends on. Nothing
// else here uses it, so this import stops `go mod tidy` from removing it.
import _ "sigs.k8s.io/cluster-api/utils/runtimesdk/server"
