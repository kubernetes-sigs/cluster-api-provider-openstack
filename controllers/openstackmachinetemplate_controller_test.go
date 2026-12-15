/*
Copyright 2025 The Kubernetes Authors.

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

	"github.com/go-logr/logr"
	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/flavors"
	"github.com/gophercloud/gophercloud/v2/openstack/image/v2/images"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/test/framework"
	capiannotations "sigs.k8s.io/cluster-api/util/annotations"
	conditions "sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	infrav1alpha1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1alpha1"
	infrav1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1beta2"
	mockclient "sigs.k8s.io/cluster-api-provider-openstack/pkg/clients/mock"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/scope"
)

var (
	flavorID = "661c21bc-be52-44e3-9d2e-8d1e11623b59"
	imageID  = "ce96e584-7ebc-46d6-9e55-987d72e3806c"
)

func TestOpenStackMachineTemplateReconciler_Reconcile_UnhappyPaths(t *testing.T) {
	ctx := t.Context()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)
	_ = infrav1alpha1.AddToScheme(scheme)
	scheme.AddKnownTypes(infrav1alpha1.SchemeGroupVersion,
		&infrav1alpha1.OpenStackServer{},
		&infrav1alpha1.OpenStackServerList{},
	)
	_ = infrav1.AddToScheme(scheme)

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test-ns"}}

	tests := []struct {
		name    string
		reqName string
		objects []client.Object
		setup   func(r *OpenStackMachineTemplateReconciler)
		wantErr string
	}{
		{
			name:    "object does not exist",
			reqName: "does-not-exist",
			objects: []client.Object{ns},
		},
		{
			name:    "marked for deletion",
			reqName: "to-be-deleted",
			objects: func() []client.Object {
				tpl := newOSMT("to-be-deleted", "c1", false, false, true)
				now := metav1.Now()
				tpl.DeletionTimestamp = &now
				tpl.Finalizers = []string{"test.finalizer.cluster.x-k8s.io"}
				return []client.Object{ns, tpl}
			}(),
		},
		{
			name:    "missing cluster owner",
			reqName: "no-cluster",
			objects: []client.Object{
				ns,
				func() *infrav1.OpenStackMachineTemplate {
					tpl := newOSMT("no-cluster", "c1", false, false, false)
					delete(tpl.Labels, clusterv1.ClusterNameLabel)
					return tpl
				}(),
			},
		},
		{
			name:    "paused cluster",
			reqName: "paused-cluster",
			objects: []client.Object{
				ns,
				newOSMT("paused-cluster", "paused-cluster", false, false, true),
				newCluster("paused-cluster", "oscluster", true),
				newOSCluster("oscluster"),
			},
		},
		{
			name:    "paused tpl",
			reqName: "paused-tpl",
			objects: []client.Object{
				ns,
				newOSMT("paused-tpl", "cluster", true, false, true),
				newCluster("cluster", "oscluster", false),
				newOSCluster("oscluster"),
			},
		},
		{
			name:    "scope factory returns error",
			reqName: "scope-error",
			objects: []client.Object{
				ns,
				newOSMT("scope-error", "c1", false, false, true),
				newCluster("c1", "oscluster", false),
				newOSCluster("oscluster"),
			},
			setup: func(r *OpenStackMachineTemplateReconciler) {
				mockCtrl := gomock.NewController(t)
				mockScopeFactory := scope.NewMockScopeFactory(mockCtrl, "proj")
				mockScopeFactory.SetClientScopeCreateError(fmt.Errorf("boom"))
				r.ScopeFactory = mockScopeFactory
				t.Cleanup(mockCtrl.Finish)
			},
			wantErr: "boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.objects...).
				WithStatusSubresource(&infrav1.OpenStackMachineTemplate{}).
				Build()

			r := &OpenStackMachineTemplateReconciler{
				Client:       cl,
				ScopeFactory: nil, // set in setup when needed
			}

			if tt.setup != nil {
				tt.setup(r)
			}

			req := ctrl.Request{
				NamespacedName: client.ObjectKey{
					Namespace: "test-ns",
					Name:      tt.reqName,
				},
			}

			_, err := reconcileUntilNoRequeue(ctx, r, req)
			if tt.wantErr == "" {
				g.Expect(err).ToNot(HaveOccurred())
			} else {
				g.Expect(err).To(HaveOccurred())
				g.Expect(err.Error()).To(ContainSubstring(tt.wantErr))
			}
		})
	}
}

func TestOpenStackMachineTemplateReconciler_reconcileNormal(t *testing.T) {
	g := NewWithT(t)
	ctx := t.Context()

	// --- Scheme setup ---
	scheme := runtime.NewScheme()
	g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
	g.Expect(infrav1.AddToScheme(scheme)).To(Succeed())

	type testCase struct {
		name    string
		tpl     *infrav1.OpenStackMachineTemplate
		expect  func(mf *scope.MockScopeFactory)
		wantErr string
		verify  func(g Gomega, tpl *infrav1.OpenStackMachineTemplate)
	}

	tests := []testCase{
		{
			name: "error getting flavor details",
			tpl:  newOSMT("test-osmt", "test-cluster", false, false, true),
			expect: func(mf *scope.MockScopeFactory) {
				mf.ComputeClient.
					EXPECT().
					GetFlavor(ctxMatcher, flavorID).
					Return(nil, fmt.Errorf("flavor-details-error"))
			},
			wantErr: "flavor-details-error",
		},
		{
			name: "error getting image details",
			tpl:  newOSMT("test-osmt", "test-cluster", false, false, true),
			expect: func(mf *scope.MockScopeFactory) {
				mf.ComputeClient.
					EXPECT().
					GetFlavor(ctxMatcher, flavorID).
					Return(&flavors.Flavor{
						VCPUs: 2, RAM: 1024, Disk: 5, Ephemeral: 1,
					}, nil)

				mf.ImageClient.
					EXPECT().
					GetImage(ctxMatcher, imageID).
					Return(nil, fmt.Errorf("image-details-error"))
			},
			wantErr: "image-details-error",
		},
		{
			name: "boot-from-image",
			tpl:  newOSMT("test-osmt", "test-cluster", false, false, true),
			expect: func(mf *scope.MockScopeFactory) {
				mf.ComputeClient.
					EXPECT().
					GetFlavor(ctxMatcher, flavorID).
					Return(&flavors.Flavor{
						VCPUs:     4,
						RAM:       8192,
						Disk:      50,
						Ephemeral: 10,
					}, nil)

				mf.ImageClient.
					EXPECT().
					GetImage(ctxMatcher, imageID).
					Return(&images.Image{
						ID: imageID,
						Properties: map[string]any{
							imagePropertyForOS: "linux",
						},
					}, nil)
			},
			wantErr: "",
			verify: func(g Gomega, tpl *infrav1.OpenStackMachineTemplate) {
				// CPU = 4 cores
				expCPU := *resource.NewQuantity(4, resource.DecimalSI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceCPU]).To(Equal(expCPU))

				// Memory = 8192 MiB → bytes
				ramBytes := int64(8192) * 1024 * 1024
				expMem := *resource.NewQuantity(ramBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceMemory]).To(Equal(expMem))

				// Ephemeral = 10 GiB → bytes
				ephBytes := int64(10) * 1024 * 1024 * 1024
				expEph := *resource.NewQuantity(ephBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceEphemeralStorage]).To(Equal(expEph))

				// Storage = Disk = 50 GiB → bytes (because RootVolume is nil)
				storageBytes := int64(50) * 1024 * 1024 * 1024
				expStorage := *resource.NewQuantity(storageBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceStorage]).To(Equal(expStorage))

				// OS property
				g.Expect(tpl.Status.NodeInfo.OperatingSystem).To(Equal("linux"))
			},
		},
		{
			name: "boot-from-volume",
			tpl:  newOSMT("test-osmt", "test-cluster", false, true, true),
			expect: func(mf *scope.MockScopeFactory) {
				mf.ComputeClient.
					EXPECT().
					GetFlavor(ctxMatcher, flavorID).
					Return(&flavors.Flavor{
						VCPUs:     4,
						RAM:       8192,
						Disk:      50,
						Ephemeral: 10,
					}, nil)

				mf.ImageClient.
					EXPECT().
					GetImage(ctxMatcher, imageID).
					Return(&images.Image{
						ID: imageID,
						Properties: map[string]any{
							imagePropertyForOS: "linux",
						},
					}, nil)
			},
			wantErr: "",
			verify: func(g Gomega, tpl *infrav1.OpenStackMachineTemplate) {
				// CPU = 4 cores
				expCPU := *resource.NewQuantity(4, resource.DecimalSI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceCPU]).To(Equal(expCPU))

				// Memory = 8192 MiB → bytes
				ramBytes := int64(8192) * 1024 * 1024
				expMem := *resource.NewQuantity(ramBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceMemory]).To(Equal(expMem))

				// Ephemeral = 10 GiB → bytes
				ephBytes := int64(10) * 1024 * 1024 * 1024
				expEph := *resource.NewQuantity(ephBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceEphemeralStorage]).To(Equal(expEph))

				// Storage = Disk = 100 GiB → bytes (because RootVolume is set)
				storageBytes := int64(100) * 1024 * 1024 * 1024
				expStorage := *resource.NewQuantity(storageBytes, resource.BinarySI)
				g.Expect(tpl.Status.Capacity[corev1.ResourceStorage]).To(Equal(expStorage))

				// OS property
				g.Expect(tpl.Status.NodeInfo.OperatingSystem).To(Equal("linux"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			// fake k8s client (used by GetImageID)
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				Build()

			// gomock controller
			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()

			// CAPO's MockScopeFactory (this is the key)
			mf := scope.NewMockScopeFactory(mockCtrl, "proj")

			// The scope this function expects:
			log := ctrl.Log.WithName("test")
			withLogger := scope.NewWithLogger(mf, log)

			// reconciler
			r := &OpenStackMachineTemplateReconciler{
				Client:       k8sClient,
				ScopeFactory: mf,
			}

			tpl := tt.tpl.DeepCopy()

			tt.expect(mf)

			err := r.reconcileNormal(ctx, withLogger, "", tpl)

			if tt.wantErr == "" {
				g.Expect(err).ToNot(HaveOccurred())
				if tt.verify != nil {
					tt.verify(g, tpl)
				}
			} else {
				g.Expect(err).To(HaveOccurred())
				g.Expect(err.Error()).To(ContainSubstring(tt.wantErr))
			}
		})
	}
}

func newOSMT(name, clusterName string, paused bool, rootVolume bool, ownerRef bool) *infrav1.OpenStackMachineTemplate {
	osmt := &infrav1.OpenStackMachineTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "test-ns",
			Name:      name,
			Labels: map[string]string{
				clusterv1.ClusterNameLabel: clusterName,
			},
		},
		Spec: infrav1.OpenStackMachineTemplateSpec{
			Template: infrav1.OpenStackMachineTemplateResource{
				Spec: infrav1.OpenStackMachineSpec{
					Flavor: infrav1.FlavorParam{
						ID: ptr.To(flavorID),
					},
					Image: infrav1.ImageParam{
						ID: &imageID,
					},
				},
			},
		},
	}

	if rootVolume {
		osmt.Spec.Template.Spec.RootVolume = &infrav1.RootVolume{
			SizeGiB: 100,
		}
	}

	if ownerRef {
		osmt.OwnerReferences = append(osmt.OwnerReferences, metav1.OwnerReference{
			APIVersion: clusterv1.GroupVersion.String(),
			Kind:       "Cluster",
			Name:       clusterName,
			UID:        types.UID("291655c1-d923-4b50-8a3b-d552c03e33a7"),
		})
	}

	if paused {
		capiannotations.AddAnnotations(osmt, map[string]string{
			clusterv1.PausedAnnotation: "true",
		})
	}

	return osmt
}

func newCluster(name, infraName string, paused bool) *clusterv1.Cluster {
	c := &clusterv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "test-ns",
			Name:      name,
		},
		Spec: clusterv1.ClusterSpec{
			InfrastructureRef: clusterv1.ContractVersionedObjectReference{
				APIGroup: infrav1.GroupName,
				Kind:     "OpenStackCluster",
				Name:     infraName,
			},
		},
	}
	if paused {
		c.Spec.Paused = &paused
	}
	return c
}

func newOSCluster(name string) *infrav1.OpenStackCluster {
	return &infrav1.OpenStackCluster{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "test-ns",
			Name:      name,
		},
	}
}

func TestReconcileAllowedAddressPairs(t *testing.T) {
	ctx := t.Context()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = clusterv1.AddToScheme(scheme)
	_ = infrav1alpha1.AddToScheme(scheme)
	scheme.AddKnownTypes(infrav1alpha1.SchemeGroupVersion,
		&infrav1alpha1.OpenStackServer{},
		&infrav1alpha1.OpenStackServerList{},
	)
	_ = infrav1.AddToScheme(scheme)
	_ = infrav1alpha1.AddToScheme(scheme)

	const (
		testNS      = "test-ns"
		osmtName    = "test-osmt"
		msName      = "test-ms"
		machineName = "test-machine"
		osmName     = "test-osm"
		testCluster = "test-cluster"
		portID      = "port-uuid-1234"
	)

	makeOSMTWithPorts := func(pairs []infrav1.AddressPair) *infrav1.OpenStackMachineTemplate {
		return &infrav1.OpenStackMachineTemplate{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: osmtName},
			Spec: infrav1.OpenStackMachineTemplateSpec{
				Template: infrav1.OpenStackMachineTemplateResource{
					Spec: infrav1.OpenStackMachineSpec{
						Ports: []infrav1.PortOpts{
							{
								ResolvedPortSpecFields: infrav1.ResolvedPortSpecFields{
									AllowedAddressPairs: pairs,
								},
							},
						},
					},
				},
			},
		}
	}

	makeMS := func() *clusterv1.MachineSet {
		return &clusterv1.MachineSet{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testNS,
				Name:      msName,
				Labels:    map[string]string{clusterv1.ClusterNameLabel: testCluster},
			},
			Spec: clusterv1.MachineSetSpec{
				Template: clusterv1.MachineTemplateSpec{
					Spec: clusterv1.MachineSpec{
						InfrastructureRef: clusterv1.ContractVersionedObjectReference{
							Name: osmtName,
						},
					},
				},
			},
		}
	}

	makeMachine := func() *clusterv1.Machine {
		return &clusterv1.Machine{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testNS,
				Name:      machineName,
				Labels:    map[string]string{clusterv1.ClusterNameLabel: testCluster},
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "MachineSet", Name: msName, APIVersion: clusterv1.GroupVersion.String()},
				},
			},
			Spec: clusterv1.MachineSpec{
				InfrastructureRef: clusterv1.ContractVersionedObjectReference{Name: osmName},
			},
		}
	}

	makeOSM := func(annotationVal string) *infrav1.OpenStackMachine {
		osm := &infrav1.OpenStackMachine{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: osmName},
		}
		if annotationVal != "" {
			osm.Annotations = map[string]string{annotationAllowedAddressPairs: annotationVal}
		}
		return osm
	}

	makeOSS := func() *infrav1alpha1.OpenStackServer {
		return &infrav1alpha1.OpenStackServer{
			ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: osmName},
			Status: infrav1alpha1.OpenStackServerStatus{
				Resources: &infrav1alpha1.ServerResources{
					Ports: []infrav1.PortStatus{{ID: portID}},
				},
			},
		}
	}

	tests := []struct {
		name        string
		osmt        *infrav1.OpenStackMachineTemplate
		clusterName string
		objects     []client.Object
		setupMock   func(nc *mockclient.MockNetworkClient)
		wantErr     string
		verify      func(g Gomega, cl client.Client)
	}{
		{
			name:        "no ports in template - skip",
			clusterName: testCluster,
			osmt: &infrav1.OpenStackMachineTemplate{
				ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: osmtName},
			},
			setupMock: func(_ *mockclient.MockNetworkClient) {},
		},
		{
			name:        "empty clusterName - skip",
			clusterName: "",
			osmt:        makeOSMTWithPorts(nil),
			setupMock:   func(_ *mockclient.MockNetworkClient) {},
		},
		{
			name:        "annotation already matches desired - skip UpdatePort",
			clusterName: testCluster,
			// ports: 1 port with nil AllowedAddressPairs → JSON: [null]
			osmt: makeOSMTWithPorts(nil),
			objects: []client.Object{
				makeMS(),
				makeMachine(),
				makeOSM("[null]"),
				makeOSS(),
			},
			setupMock: func(_ *mockclient.MockNetworkClient) {
				// no UpdatePort expected
			},
		},
		{
			name:        "osm has no status resources - skip",
			clusterName: testCluster,
			osmt:        makeOSMTWithPorts(nil),
			objects: []client.Object{
				makeMS(),
				makeMachine(),
				&infrav1.OpenStackMachine{
					ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: osmName},
				},
				// no OpenStackServer → reconciler will skip (NotFound → continue)
			},
			setupMock: func(_ *mockclient.MockNetworkClient) {},
		},
		{
			name:        "update succeeds - UpdatePort called and annotation set",
			clusterName: testCluster,
			osmt:        makeOSMTWithPorts([]infrav1.AddressPair{{IPAddress: "192.0.2.100"}}),
			objects:     []client.Object{makeMS(), makeMachine(), makeOSM(""), makeOSS()},
			setupMock: func(nc *mockclient.MockNetworkClient) {
				nc.EXPECT().
					UpdatePort(ctxMatcher, portID, gomock.Any()).
					Return(nil, nil)
			},
			verify: func(g Gomega, cl client.Client) {
				osm := &infrav1.OpenStackMachine{}
				g.Expect(cl.Get(ctx, client.ObjectKey{Namespace: testNS, Name: osmName}, osm)).To(Succeed())
				g.Expect(osm.Annotations).To(HaveKey(annotationAllowedAddressPairs))
				g.Expect(osm.Annotations[annotationAllowedAddressPairs]).To(ContainSubstring("192.0.2.100"))
			},
		},
		{
			name:        "UpdatePort error - propagated",
			clusterName: testCluster,
			osmt:        makeOSMTWithPorts([]infrav1.AddressPair{{IPAddress: "192.0.2.100"}}),
			objects:     []client.Object{makeMS(), makeMachine(), makeOSM(""), makeOSS()},
			setupMock: func(nc *mockclient.MockNetworkClient) {
				nc.EXPECT().
					UpdatePort(ctxMatcher, portID, gomock.Any()).
					Return(nil, fmt.Errorf("neutron error"))
			},
			wantErr: "neutron error",
		},
		{
			// Regression: ports without pairs and no annotation used to be PUT anyway,
			// which returns 403 on networks the project doesn't own.
			name:        "no pairs in template and no annotation - no UpdatePort, annotation backfilled",
			clusterName: testCluster,
			osmt:        makeOSMTWithPorts(nil),
			objects:     []client.Object{makeMS(), makeMachine(), makeOSM(""), makeOSS()},
			setupMock: func(_ *mockclient.MockNetworkClient) {
				// no UpdatePort expected; any call fails the test
			},
			verify: func(g Gomega, cl client.Client) {
				osm := &infrav1.OpenStackMachine{}
				g.Expect(cl.Get(ctx, client.ObjectKey{Namespace: testNS, Name: osmName}, osm)).To(Succeed())
				g.Expect(osm.Annotations[annotationAllowedAddressPairs]).To(Equal("[null]"))
			},
		},
		{
			name:        "pairs removed from template - UpdatePort still called to clear them",
			clusterName: testCluster,
			osmt:        makeOSMTWithPorts(nil),
			objects: []client.Object{
				makeMS(),
				makeMachine(),
				makeOSM(`[[{"ipAddress":"192.0.2.100"}]]`),
				makeOSS(),
			},
			setupMock: func(nc *mockclient.MockNetworkClient) {
				nc.EXPECT().
					UpdatePort(ctxMatcher, portID, gomock.Any()).
					Return(nil, nil)
			},
			verify: func(g Gomega, cl client.Client) {
				osm := &infrav1.OpenStackMachine{}
				g.Expect(cl.Get(ctx, client.ObjectKey{Namespace: testNS, Name: osmName}, osm)).To(Succeed())
				g.Expect(osm.Annotations[annotationAllowedAddressPairs]).To(Equal("[null]"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNS}}
			allObjects := append([]client.Object{ns, tt.osmt}, tt.objects...)

			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(allObjects...).
				WithStatusSubresource(&infrav1alpha1.OpenStackServer{}).
				Build()

			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()

			mf := scope.NewMockScopeFactory(mockCtrl, "proj")
			tt.setupMock(mf.NetworkClient)

			log := ctrl.Log.WithName("test")
			s := scope.NewWithLogger(mf, log)

			r := &OpenStackMachineTemplateReconciler{Client: cl}

			err := r.reconcileAllowedAddressPairs(ctx, s, tt.clusterName, tt.osmt)

			if tt.wantErr != "" {
				g.Expect(err).To(HaveOccurred())
				g.Expect(err.Error()).To(ContainSubstring(tt.wantErr))
			} else {
				g.Expect(err).ToNot(HaveOccurred())
				if tt.verify != nil {
					tt.verify(g, cl)
				}
			}
		})
	}
}

var _ = Describe("OpenStackMachineTemplate controller", func() {
	var (
		testOSMT        *infrav1.OpenStackMachineTemplate
		testCluster     *clusterv1.Cluster
		testOSCluster   *infrav1.OpenStackCluster
		testNamespace   string
		osmtReconciler  *OpenStackMachineTemplateReconciler
		osmtMockCtrl    *gomock.Controller
		osmtMockFactory *scope.MockScopeFactory
		testNum         int
	)

	testOSClusterName := "test-oscluster"

	BeforeEach(func(ctx SpecContext) {
		testNum++
		testNamespace = fmt.Sprintf("osmt-test-%d", testNum)

		testOSCluster = &infrav1.OpenStackCluster{
			TypeMeta: metav1.TypeMeta{
				APIVersion: infrav1.SchemeGroupVersion.Group + "/" + infrav1.SchemeGroupVersion.Version,
				Kind:       "OpenStackCluster",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      testOSClusterName,
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: clusterv1.GroupVersion.String(),
						Kind:       "Cluster",
						Name:       capiClusterName,
						UID:        types.UID("cluster-uid"),
					},
				},
			},
			Spec: infrav1.OpenStackClusterSpec{
				IdentityRef: infrav1.OpenStackIdentityReference{
					Name:      "test-creds",
					CloudName: "openstack",
				},
			},
		}

		testCluster = &clusterv1.Cluster{
			TypeMeta: metav1.TypeMeta{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      capiClusterName,
				Namespace: testNamespace,
			},
			Spec: clusterv1.ClusterSpec{
				InfrastructureRef: clusterv1.ContractVersionedObjectReference{
					APIGroup: infrav1.GroupName,
					Kind:     "OpenStackCluster",
					Name:     testOSClusterName,
				},
			},
		}

		testOSMT = &infrav1.OpenStackMachineTemplate{
			TypeMeta: metav1.TypeMeta{
				APIVersion: infrav1.SchemeGroupVersion.Group + "/" + infrav1.SchemeGroupVersion.Version,
				Kind:       "OpenStackMachineTemplate",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-osmt",
				Namespace: testNamespace,
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: capiClusterName,
				},
			},
			Spec: infrav1.OpenStackMachineTemplateSpec{
				Template: infrav1.OpenStackMachineTemplateResource{
					Spec: infrav1.OpenStackMachineSpec{
						Flavor: infrav1.FlavorParam{
							ID: ptr.To(flavorID),
						},
						Image: infrav1.ImageParam{
							ID: &imageID,
						},
					},
				},
			},
		}

		input := framework.CreateNamespaceInput{
			Creator: k8sClient,
			Name:    testNamespace,
		}
		framework.CreateNamespace(ctx, input)

		osmtMockCtrl = gomock.NewController(GinkgoT())
		osmtMockFactory = scope.NewMockScopeFactory(osmtMockCtrl, "")
		osmtReconciler = &OpenStackMachineTemplateReconciler{
			Client:       k8sClient,
			ScopeFactory: osmtMockFactory,
		}
	})

	AfterEach(func(ctx SpecContext) {
		orphan := metav1.DeletePropagationOrphan
		deleteOptions := client.DeleteOptions{
			PropagationPolicy: &orphan,
		}

		// Remove finalizers and delete openstackmachinetemplate
		patchHelper, err := patch.NewHelper(testOSMT, k8sClient)
		Expect(err).To(BeNil())
		testOSMT.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, testOSMT)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, testOSMT, &deleteOptions)
		Expect(err).To(BeNil())

		err = k8sClient.Delete(ctx, testCluster, &deleteOptions)
		Expect(client.IgnoreNotFound(err)).To(BeNil())
		err = k8sClient.Delete(ctx, testOSCluster, &deleteOptions)
		Expect(client.IgnoreNotFound(err)).To(BeNil())
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when credentials secret is missing", func(ctx SpecContext) {
		testOSMT.SetName("missing-osmt-credentials")

		// Create cluster first to get the UID
		err := k8sClient.Create(ctx, testCluster)
		Expect(err).To(BeNil())

		// Fetch the cluster to get the generated UID
		createdCluster := &clusterv1.Cluster{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testCluster.Name, Namespace: testCluster.Namespace}, createdCluster)).To(BeNil())

		// Set owner reference on OSMT with correct UID
		testOSMT.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       createdCluster.Name,
				UID:        createdCluster.UID,
			},
		}

		err = k8sClient.Create(ctx, testOSCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testOSMT)
		Expect(err).To(BeNil())

		credentialsErr := fmt.Errorf("secret not found: non-existent-secret")
		osmtMockFactory.SetClientScopeCreateError(credentialsErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testOSMT.Name,
				Namespace: testOSMT.Namespace,
			},
		}
		result, err := reconcileUntilNoRequeue(ctx, osmtReconciler, req)

		Expect(err).To(MatchError(credentialsErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachineTemplate to verify the condition was set
		updatedOSMT := &infrav1.OpenStackMachineTemplate{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testOSMT.Name, Namespace: testOSMT.Namespace}, updatedOSMT)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedOSMT, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedOSMT, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when namespace is denied access to ClusterIdentity", func(ctx SpecContext) {
		testOSMT.SetName("identity-access-denied-osmt")

		// Create cluster first to get the UID
		err := k8sClient.Create(ctx, testCluster)
		Expect(err).To(BeNil())

		// Fetch the cluster to get the generated UID
		createdCluster := &clusterv1.Cluster{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testCluster.Name, Namespace: testCluster.Namespace}, createdCluster)).To(BeNil())

		// Set owner reference on OSMT with correct UID
		testOSMT.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       createdCluster.Name,
				UID:        createdCluster.UID,
			},
		}

		err = k8sClient.Create(ctx, testOSCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testOSMT)
		Expect(err).To(BeNil())

		identityAccessErr := &scope.IdentityAccessDeniedError{
			IdentityName:       "test-cluster-identity",
			RequesterNamespace: testNamespace,
		}
		osmtMockFactory.SetClientScopeCreateError(identityAccessErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testOSMT.Name,
				Namespace: testOSMT.Namespace,
			},
		}
		result, err := reconcileUntilNoRequeue(ctx, osmtReconciler, req)

		Expect(err).To(MatchError(identityAccessErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachineTemplate to verify the condition was set
		updatedOSMT := &infrav1.OpenStackMachineTemplate{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testOSMT.Name, Namespace: testOSMT.Namespace}, updatedOSMT)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedOSMT, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedOSMT, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})

	It("should stop reconciling and set the paused condition when the cluster is paused", func(ctx context.Context) {
		ctx = logr.NewContext(ctx, GinkgoLogr)
		testCluster.Spec.Paused = new(true)
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())

		// Fetch the cluster to get the generated UID
		createdCluster := &clusterv1.Cluster{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testCluster.Name, Namespace: testCluster.Namespace}, createdCluster)).To(BeNil())

		// Set owner reference on OSMT with correct UID
		testOSMT.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       createdCluster.Name,
				UID:        createdCluster.UID,
			},
		}
		Expect(k8sClient.Create(ctx, testOSMT)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testOSMT.Name,
				Namespace: testOSMT.Namespace,
			},
		}
		result, err := osmtReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachineTemplate to verify the condition was set
		updatedOSMT := &infrav1.OpenStackMachineTemplate{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testOSMT.Name, Namespace: testOSMT.Namespace}, updatedOSMT)).To(BeNil())

		condition := conditions.Get(updatedOSMT, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Message).To(ContainSubstring("Cluster spec.paused is set to true"))
	})

	It("should stop reconciling and set the paused condition when the openstack machine template has the paused annotation", func(ctx context.Context) {
		ctx = logr.NewContext(ctx, GinkgoLogr)
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())

		// Fetch the cluster to get the generated UID
		createdCluster := &clusterv1.Cluster{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testCluster.Name, Namespace: testCluster.Namespace}, createdCluster)).To(BeNil())

		// Set owner reference on OSMT with correct UID
		testOSMT.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       createdCluster.Name,
				UID:        createdCluster.UID,
			},
		}
		if testOSMT.Annotations == nil {
			testOSMT.Annotations = map[string]string{}
		}
		testOSMT.Annotations[clusterv1.PausedAnnotation] = ""

		Expect(k8sClient.Create(ctx, testOSMT)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testOSMT.Name,
				Namespace: testOSMT.Namespace,
			},
		}
		result, err := osmtReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachineTemplate to verify the condition was set
		updatedOSMT := &infrav1.OpenStackMachineTemplate{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testOSMT.Name, Namespace: testOSMT.Namespace}, updatedOSMT)).To(BeNil())

		condition := conditions.Get(updatedOSMT, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Message).To(ContainSubstring("has the cluster.x-k8s.io/paused annotation"))
	})

	It("should set the paused condition with NotPaused when cluster or OpenStackMachineTemplate is not paused", func(ctx context.Context) {
		ctx = logr.NewContext(ctx, GinkgoLogr)
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())

		// Fetch the cluster to get the generated UID
		createdCluster := &clusterv1.Cluster{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testCluster.Name, Namespace: testCluster.Namespace}, createdCluster)).To(BeNil())

		// Set owner reference on OSMT with correct UID
		testOSMT.OwnerReferences = []metav1.OwnerReference{
			{
				APIVersion: clusterv1.GroupVersion.String(),
				Kind:       "Cluster",
				Name:       createdCluster.Name,
				UID:        createdCluster.UID,
			},
		}
		Expect(k8sClient.Create(ctx, testOSMT)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testOSMT.Name,
				Namespace: testOSMT.Namespace,
			},
		}
		result, err := osmtReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result.RequeueAfter).NotTo(BeZero())

		// Fetch the updated OpenStackMachineTemplate to verify the condition was set
		updatedOSMT := &infrav1.OpenStackMachineTemplate{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testOSMT.Name, Namespace: testOSMT.Namespace}, updatedOSMT)).To(BeNil())

		condition := conditions.Get(updatedOSMT, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal(clusterv1.NotPausedReason))
	})
})
