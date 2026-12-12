/*
Copyright 2020 The Kubernetes Authors.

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

package controllers

import (
	"context"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/test/framework"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	infrav1alpha1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1alpha1"
	infrav1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1beta2"
	"sigs.k8s.io/cluster-api-provider-openstack/test/helpers/external"
)

// These tests use Ginkgo (BDD-style Go testing framework). Refer to
// http://onsi.github.io/ginkgo/ to learn more about Ginkgo.

const (
	capiClusterName = "capi-cluster"
)

var (
	cfg       *rest.Config
	k8sClient client.Client
	testEnv   *envtest.Environment
)

func TestAPIs(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "Controller Suite")
}

// See https://github.com/onsi/ginkgo/blob/ver2/docs/MIGRATING_TO_V2.md#removed-async-testing
var _ = BeforeSuite(func() {
	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "config", "crd", "bases"),
		},
		// Add fake CAPI CRDs that we reference
		CRDs: []*apiextensionsv1.CustomResourceDefinition{
			external.TestClusterCRD.DeepCopy(),
			external.TestMachineCRD.DeepCopy(),
			external.TestIPAddressClaimCRD.DeepCopy(),
			external.TestIPAddressCRD.DeepCopy(),
		},
	}

	var err error
	cfg, err = testEnv.Start()
	Expect(err).ToNot(HaveOccurred())
	Expect(cfg).ToNot(BeNil())

	err = infrav1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	err = infrav1alpha1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	framework.TryAddDefaultSchemes(scheme.Scheme)
	err = clusterv1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	// +kubebuilder:scaffold:scheme

	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).ToNot(HaveOccurred())
	Expect(k8sClient).ToNot(BeNil())
})

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	err := testEnv.Stop()
	Expect(err).ToNot(HaveOccurred())
})

var _ = Describe("EnvTest sanity check", func() {
	ctx = context.TODO()
	It("should be able to create a namespace", func() {
		testNamespace := "capo-test"
		namespacedName := types.NamespacedName{
			Name: testNamespace,
		}
		namespaceInput := framework.CreateNamespaceInput{
			Creator: k8sClient,
			Name:    testNamespace,
		}

		// Create the namespace
		namespace := framework.CreateNamespace(ctx, namespaceInput)
		// Check the result
		namespaceResult := &corev1.Namespace{}
		err := k8sClient.Get(ctx, namespacedName, namespaceResult)
		Expect(err).To(BeNil())
		Expect(namespaceResult).To(Equal(namespace))

		// Clean up
		foregroundDeletePropagation := metav1.DeletePropagationForeground
		err = k8sClient.Delete(ctx, namespace, &client.DeleteOptions{PropagationPolicy: &foregroundDeletePropagation})
		Expect(err).To(BeNil())
		// Note: Since the controller-manager is not part of envtest the namespace
		// will actually stay in "Terminating" state and never be completely gone.
	})
})

// reconcileUntilNoRequeue runs reconciliation until the result has neither Requeue nor RequeueAfter set.
func reconcileUntilNoRequeue(ctx context.Context, r reconcile.Reconciler, req ctrl.Request) (ctrl.Result, error) {
	var result ctrl.Result
	var err error

	for {
		result, err = r.Reconcile(ctx, req)
		if err != nil || (result.RequeueAfter == 0 && !result.Requeue) { //nolint
			break
		}
	}

	return result, err
}
