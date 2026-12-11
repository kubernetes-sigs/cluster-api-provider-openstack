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

package controllers

import (
	"context"
	"fmt"
	"testing"

	"github.com/go-logr/logr/testr"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/extensions/layer3/floatingips"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	ipamv1 "sigs.k8s.io/cluster-api/api/ipam/v1beta2"
	"sigs.k8s.io/cluster-api/test/framework"
	conditions "sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	infrav1alpha1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1alpha1"
	infrav1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1beta2"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/clients/mock"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/scope"
)

var _ = Describe("OpenStackFloatingIPPool controller", func() {
	var (
		testPool        *infrav1alpha1.OpenStackFloatingIPPool
		testNamespace   string
		poolReconciler  *OpenStackFloatingIPPoolReconciler
		poolMockCtrl    *gomock.Controller
		poolMockFactory *scope.MockScopeFactory
		testNum         int
	)

	BeforeEach(func() {
		testNum++
		testNamespace = fmt.Sprintf("pool-test-%d", testNum)

		testPool = &infrav1alpha1.OpenStackFloatingIPPool{
			TypeMeta: metav1.TypeMeta{
				APIVersion: infrav1alpha1.SchemeGroupVersion.Group + "/" + infrav1alpha1.SchemeGroupVersion.Version,
				Kind:       "OpenStackFloatingIPPool",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-pool",
				Namespace: testNamespace,
			},
			Spec: infrav1alpha1.OpenStackFloatingIPPoolSpec{
				IdentityRef: infrav1.OpenStackIdentityReference{
					Name:      "test-creds",
					CloudName: "openstack",
				},
				ReclaimPolicy: infrav1alpha1.ReclaimDelete,
			},
		}

		input := framework.CreateNamespaceInput{
			Creator: k8sClient,
			Name:    testNamespace,
		}
		framework.CreateNamespace(ctx, input)

		poolMockCtrl = gomock.NewController(GinkgoT())
		poolMockFactory = scope.NewMockScopeFactory(poolMockCtrl, "")
		poolReconciler = &OpenStackFloatingIPPoolReconciler{
			Client:       k8sClient,
			ScopeFactory: poolMockFactory,
		}
	})

	AfterEach(func() {
		orphan := metav1.DeletePropagationOrphan
		deleteOptions := client.DeleteOptions{
			PropagationPolicy: &orphan,
		}

		// Remove finalizers and delete openstackfloatingippool
		patchHelper, err := patch.NewHelper(testPool, k8sClient)
		Expect(err).To(BeNil())
		testPool.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, testPool)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, testPool, &deleteOptions)
		Expect(err).To(BeNil())
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when credentials secret is missing", func() {
		testPool.SetName("missing-pool-credentials")
		testPool.Spec.IdentityRef = infrav1.OpenStackIdentityReference{
			Type:      "Secret",
			Name:      "non-existent-secret",
			CloudName: "openstack",
		}

		err := k8sClient.Create(ctx, testPool)
		Expect(err).To(BeNil())

		credentialsErr := fmt.Errorf("secret not found: non-existent-secret")
		poolMockFactory.SetClientScopeCreateError(credentialsErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testPool.Name,
				Namespace: testPool.Namespace,
			},
		}
		result, err := poolReconciler.Reconcile(ctx, req)

		Expect(err).To(MatchError(credentialsErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackFloatingIPPool to verify the condition was set
		updatedPool := &infrav1alpha1.OpenStackFloatingIPPool{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testPool.Name, Namespace: testPool.Namespace}, updatedPool)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedPool, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedPool, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when namespace is denied access to ClusterIdentity", func() {
		testPool.SetName("identity-access-denied-pool")
		testPool.Spec.IdentityRef = infrav1.OpenStackIdentityReference{
			Type:      "ClusterIdentity",
			Name:      "test-cluster-identity",
			CloudName: "openstack",
		}

		err := k8sClient.Create(ctx, testPool)
		Expect(err).To(BeNil())

		identityAccessErr := &scope.IdentityAccessDeniedError{
			IdentityName:       "test-cluster-identity",
			RequesterNamespace: testNamespace,
		}
		poolMockFactory.SetClientScopeCreateError(identityAccessErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testPool.Name,
				Namespace: testPool.Namespace,
			},
		}
		result, err := poolReconciler.Reconcile(ctx, req)

		Expect(err).To(MatchError(identityAccessErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackFloatingIPPool to verify the condition was set
		updatedPool := &infrav1alpha1.OpenStackFloatingIPPool{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testPool.Name, Namespace: testPool.Namespace}, updatedPool)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedPool, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedPool, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})
})

const (
	poolCreatedFloatingIP  = "203.0.113.20"
	preAllocatedFloatingIP = "203.0.113.10"
)

func newTestFloatingIPPool(preAllocated []string, availableIPs []string) *infrav1alpha1.OpenStackFloatingIPPool {
	return &infrav1alpha1.OpenStackFloatingIPPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "test-pool",
			Namespace:  "test-namespace",
			Finalizers: []string{infrav1alpha1.OpenStackFloatingIPPoolFinalizer},
		},
		Spec: infrav1alpha1.OpenStackFloatingIPPoolSpec{
			PreAllocatedFloatingIPs: preAllocated,
			ReclaimPolicy:           infrav1alpha1.ReclaimDelete,
		},
		Status: infrav1alpha1.OpenStackFloatingIPPoolStatus{
			AvailableIPs: availableIPs,
		},
	}
}

func newFloatingIPPoolTestClient(g *WithT, objs ...client.Object) client.Client {
	s := runtime.NewScheme()
	g.Expect(infrav1alpha1.AddToScheme(s)).To(Succeed())
	g.Expect(ipamv1.AddToScheme(s)).To(Succeed())
	return fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(objs...).
		WithIndex(&ipamv1.IPAddress{}, infrav1alpha1.OpenStackFloatingIPPoolNameIndex, func(o client.Object) []string {
			return []string{o.(*ipamv1.IPAddress).Spec.PoolRef.Name}
		}).
		Build()
}

// expectFloatingIPLookup makes the network client return fips for address.
func expectFloatingIPLookup(m *mock.MockNetworkClientMockRecorder, address string, fips ...floatingips.FloatingIP) {
	m.ListFloatingIP(floatingips.ListOpts{FloatingIP: address}).Return(fips, nil)
}

func TestOpenStackFloatingIPPoolReconciler_reconcileDelete(t *testing.T) {
	poolTag := newTestFloatingIPPool(nil, nil).GetFloatingIPTag()

	tests := []struct {
		name             string
		preAllocated     []string
		availableIPs     []string
		expect           func(m *mock.MockNetworkClientMockRecorder)
		wantAvailableIPs []string
	}{
		{
			name:         "deletes a floating IP created by the pool",
			availableIPs: []string{poolCreatedFloatingIP},
			expect: func(m *mock.MockNetworkClientMockRecorder) {
				expectFloatingIPLookup(m, poolCreatedFloatingIP, floatingips.FloatingIP{ID: "created-fip", FloatingIP: poolCreatedFloatingIP, Tags: []string{poolTag}})
				m.DeleteFloatingIP("created-fip").Return(nil)
			},
			wantAvailableIPs: []string{},
		},
		{
			name:         "keeps a pre-allocated floating IP that was removed from the spec",
			availableIPs: []string{preAllocatedFloatingIP},
			expect: func(m *mock.MockNetworkClientMockRecorder) {
				expectFloatingIPLookup(m, preAllocatedFloatingIP, floatingips.FloatingIP{ID: "pre-allocated-fip", FloatingIP: preAllocatedFloatingIP})
			},
			wantAvailableIPs: []string{},
		},
		{
			name:             "keeps a pre-allocated floating IP that is still in the spec",
			preAllocated:     []string{preAllocatedFloatingIP},
			availableIPs:     []string{preAllocatedFloatingIP},
			expect:           func(*mock.MockNetworkClientMockRecorder) {},
			wantAvailableIPs: []string{preAllocatedFloatingIP},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ctx := context.Background()

			pool := newTestFloatingIPPool(tt.preAllocated, tt.availableIPs)
			k8sClient := newFloatingIPPoolTestClient(g, pool)

			mockCtrl := gomock.NewController(t)
			mockScopeFactory := scope.NewMockScopeFactory(mockCtrl, "")
			tt.expect(mockScopeFactory.NetworkClient.EXPECT())

			r := &OpenStackFloatingIPPoolReconciler{Client: k8sClient, ScopeFactory: mockScopeFactory}
			g.Expect(r.reconcileDelete(ctx, scope.NewWithLogger(mockScopeFactory, testr.New(t)), pool)).To(Succeed())

			g.Expect(pool.Status.AvailableIPs).To(ConsistOf(tt.wantAvailableIPs))
			g.Expect(pool.Finalizers).NotTo(ContainElement(infrav1alpha1.OpenStackFloatingIPPoolFinalizer))
		})
	}
}

func TestOpenStackFloatingIPPoolReconciler_reconcileIPAddresses_ReclaimDelete(t *testing.T) {
	poolTag := newTestFloatingIPPool(nil, nil).GetFloatingIPTag()

	tests := []struct {
		name             string
		preAllocated     []string
		address          string
		expect           func(m *mock.MockNetworkClientMockRecorder)
		wantAvailableIPs []string
	}{
		{
			name:    "deletes a released floating IP created by the pool",
			address: poolCreatedFloatingIP,
			expect: func(m *mock.MockNetworkClientMockRecorder) {
				expectFloatingIPLookup(m, poolCreatedFloatingIP, floatingips.FloatingIP{ID: "created-fip", FloatingIP: poolCreatedFloatingIP, Tags: []string{poolTag}})
				m.DeleteFloatingIP("created-fip").Return(nil)
			},
			wantAvailableIPs: []string{},
		},
		{
			name:    "keeps a released pre-allocated floating IP that was removed from the spec and stops handing it out",
			address: preAllocatedFloatingIP,
			expect: func(m *mock.MockNetworkClientMockRecorder) {
				expectFloatingIPLookup(m, preAllocatedFloatingIP, floatingips.FloatingIP{ID: "pre-allocated-fip", FloatingIP: preAllocatedFloatingIP})
			},
			wantAvailableIPs: []string{},
		},
		{
			name:             "keeps a released pre-allocated floating IP that is still in the spec",
			preAllocated:     []string{preAllocatedFloatingIP},
			address:          preAllocatedFloatingIP,
			expect:           func(*mock.MockNetworkClientMockRecorder) {},
			wantAvailableIPs: []string{preAllocatedFloatingIP},
		},
		{
			name:    "releases an address whose floating IP no longer exists",
			address: poolCreatedFloatingIP,
			expect: func(m *mock.MockNetworkClientMockRecorder) {
				expectFloatingIPLookup(m, poolCreatedFloatingIP)
			},
			wantAvailableIPs: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			ctx := context.Background()

			pool := newTestFloatingIPPool(tt.preAllocated, nil)
			ipAddress := &ipamv1.IPAddress{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "test-claim",
					Namespace:         pool.Namespace,
					Finalizers:        []string{infrav1alpha1.DeleteFloatingIPFinalizer},
					DeletionTimestamp: ptr.To(metav1.Now()),
				},
				Spec: ipamv1.IPAddressSpec{
					ClaimRef: ipamv1.IPAddressClaimReference{Name: "test-claim"},
					PoolRef: ipamv1.IPPoolReference{
						APIGroup: infrav1alpha1.SchemeGroupVersion.Group,
						Kind:     openStackFloatingIPPool,
						Name:     pool.Name,
					},
					Address: tt.address,
					Prefix:  ptr.To(int32(32)),
				},
			}
			k8sClient := newFloatingIPPoolTestClient(g, pool, ipAddress)

			mockCtrl := gomock.NewController(t)
			mockScopeFactory := scope.NewMockScopeFactory(mockCtrl, "")
			tt.expect(mockScopeFactory.NetworkClient.EXPECT())

			r := &OpenStackFloatingIPPoolReconciler{Client: k8sClient, ScopeFactory: mockScopeFactory}
			g.Expect(r.reconcileIPAddresses(ctx, scope.NewWithLogger(mockScopeFactory, testr.New(t)), pool)).To(Succeed())

			g.Expect(pool.Status.AvailableIPs).To(ConsistOf(tt.wantAvailableIPs))
			// Removing the finalizer lets the IPAddress go away.
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(ipAddress), &ipamv1.IPAddress{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "IPAddress should be deleted, got %v", err)
		})
	}
}
