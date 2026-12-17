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
	"errors"
	"testing"

	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/loadbalancers"
	"github.com/gophercloud/gophercloud/v2/openstack/loadbalancer/v2/pools"
	. "github.com/onsi/gomega" //nolint:revive
	"go.uber.org/mock/gomock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	conditions "sigs.k8s.io/cluster-api/util/conditions"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	infrav1alpha1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1alpha1"
	infrav1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1beta2"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/scope"
)

func TestRemoveLoadBalancerMemberOfDeletedMachine(t *testing.T) {
	const kcpHook = clusterv1.PreTerminateDeleteHookAnnotationPrefix + "/kcp-cleanup"
	deleted := ptr.To(metav1.Now())

	type objects struct {
		cluster      *clusterv1.Cluster
		infraCluster *infrav1.OpenStackCluster
		machine      *clusterv1.Machine
		infraMachine *infrav1.OpenStackMachine
	}
	setup := func(t *testing.T, change func(o *objects)) (*OpenStackMachineReconciler, *scope.MockScopeFactory, ctrl.Request) {
		t.Helper()
		g := NewWithT(t)
		testScheme := runtime.NewScheme()
		g.Expect(clusterv1.AddToScheme(testScheme)).To(Succeed())
		g.Expect(infrav1.AddToScheme(testScheme)).To(Succeed())
		g.Expect(infrav1alpha1.AddToScheme(testScheme)).To(Succeed())

		meta := metav1.ObjectMeta{Name: "c", Namespace: namespace}
		o := &objects{
			cluster: &clusterv1.Cluster{ObjectMeta: meta, Spec: clusterv1.ClusterSpec{
				InfrastructureRef: clusterv1.ContractVersionedObjectReference{Name: "c"},
			}},
			infraCluster: &infrav1.OpenStackCluster{ObjectMeta: meta, Spec: infrav1.OpenStackClusterSpec{
				APIServer:            &infrav1.APIServer{ManagedLoadBalancer: &infrav1.APIServerLoadBalancer{Enabled: ptr.To(true)}},
				ControlPlaneEndpoint: &clusterv1.APIEndpoint{Host: "192.0.2.1", Port: 6443},
			}},
			machine: &clusterv1.Machine{ObjectMeta: metav1.ObjectMeta{
				Name: "m", Namespace: namespace, UID: "m",
				Labels: map[string]string{
					clusterv1.ClusterNameLabel:         "c",
					clusterv1.MachineControlPlaneLabel: "",
				},
				Annotations:       map[string]string{kcpHook: ""},
				Finalizers:        []string{clusterv1.MachineFinalizer},
				DeletionTimestamp: deleted,
			}},
			infraMachine: &infrav1.OpenStackMachine{ObjectMeta: metav1.ObjectMeta{
				Name: "m", Namespace: namespace,
				Finalizers: []string{infrav1.MachineFinalizer},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: clusterv1.GroupVersion.String(), Kind: "Machine", Name: "m", UID: "m",
				}},
			}, Status: infrav1.OpenStackMachineStatus{
				// Without this condition, the first reconcile only adds it.
				Conditions: []metav1.Condition{{
					Type: clusterv1.PausedCondition, Status: metav1.ConditionFalse, Reason: clusterv1.NotPausedReason,
				}},
			}},
		}
		if change != nil {
			change(o)
		}
		k8sClient := fake.NewClientBuilder().WithScheme(testScheme).
			WithObjects(o.cluster, o.infraCluster, o.machine, o.infraMachine).
			WithStatusSubresource(&infrav1.OpenStackMachine{}).
			Build()
		factory := scope.NewMockScopeFactory(gomock.NewController(t), "")
		return &OpenStackMachineReconciler{Client: k8sClient, ScopeFactory: factory}, factory,
			ctrl.Request{NamespacedName: client.ObjectKeyFromObject(o.infraMachine)}
	}
	hooks := func(g Gomega, r *OpenStackMachineReconciler, req ctrl.Request) map[string]string {
		machine := &clusterv1.Machine{}
		g.Expect(r.Client.Get(t.Context(), req.NamespacedName, machine)).To(Succeed())
		return machine.Annotations
	}

	t.Run("removes the member before it lets the deletion go on", func(t *testing.T) {
		g := NewWithT(t)
		r, factory, req := setup(t, nil)
		lb := factory.LbClient.EXPECT()
		active := loadbalancers.LoadBalancer{ID: "lb", ProvisioningStatus: "ACTIVE"}
		lb.ListLoadBalancers(gomock.Any()).Return([]loadbalancers.LoadBalancer{active}, nil).AnyTimes()
		lb.GetLoadBalancer("lb").Return(&active, nil).AnyTimes()
		lb.ListPools(gomock.Any()).Return([]pools.Pool{{ID: "pool"}}, nil).AnyTimes()
		lb.ListPoolMember("pool", gomock.Any()).Return([]pools.Member{{ID: "member"}}, nil).AnyTimes()
		lb.DeletePoolMember("pool", "member").DoAndReturn(func(_, _ string) error {
			g.Expect(hooks(g, r, req)).To(HaveKey(loadBalancerMemberHook))
			return nil
		}).Times(1)

		_, err := r.Reconcile(t.Context(), req)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(hooks(g, r, req)).To(HaveKey(loadBalancerMemberHook))
		infraMachine := &infrav1.OpenStackMachine{}
		g.Expect(r.Client.Get(t.Context(), req.NamespacedName, infraMachine)).To(Succeed())
		g.Expect(conditions.GetReason(infraMachine, infrav1.APIServerIngressReadyCondition)).To(Equal(infrav1.LoadBalancerMemberRemovedReason))

		// The hook stays away afterwards.
		for range 2 {
			_, err = r.Reconcile(t.Context(), req)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(hooks(g, r, req)).To(Equal(map[string]string{kcpHook: ""}))
		}
	})

	t.Run("keeps the hook when the member can't be removed", func(t *testing.T) {
		g := NewWithT(t)
		r, factory, req := setup(t, nil)
		factory.LbClient.EXPECT().ListLoadBalancers(gomock.Any()).Return(nil, errors.New("no")).AnyTimes()

		_, err := r.Reconcile(t.Context(), req)
		g.Expect(err).To(HaveOccurred())
		g.Expect(hooks(g, r, req)).To(HaveKey(loadBalancerMemberHook))
	})

	for name, change := range map[string]func(o *objects){
		"not deleted":       func(o *objects) { o.machine.DeletionTimestamp = nil },
		"worker":            func(o *objects) { delete(o.machine.Labels, clusterv1.MachineControlPlaneLabel) },
		"no load balancer":  func(o *objects) { o.infraCluster.Spec.APIServer = nil },
		"infra deleted too": func(o *objects) { o.infraMachine.DeletionTimestamp = deleted },
		"cluster deleted": func(o *objects) {
			o.cluster.DeletionTimestamp = deleted
			o.cluster.Finalizers = []string{clusterv1.ClusterFinalizer}
		},
	} {
		t.Run("removes a leftover hook: "+name, func(t *testing.T) {
			g := NewWithT(t)
			r, factory, req := setup(t, func(o *objects) {
				change(o)
				o.machine.Annotations[loadBalancerMemberHook] = ""
			})
			// Stop after the part that is tested here.
			factory.SetClientScopeCreateError(errors.New("stop"))

			_, err := r.Reconcile(t.Context(), req)
			g.Expect(err).To(MatchError("stop"))
			g.Expect(hooks(g, r, req)).To(Equal(map[string]string{kcpHook: ""}))
		})
	}
}
