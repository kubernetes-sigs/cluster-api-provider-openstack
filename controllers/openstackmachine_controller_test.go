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
	"fmt"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	"github.com/gophercloud/gophercloud/v2/openstack/networking/v2/extensions/layer3/floatingips"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/test/framework"
	conditions "sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/cluster-api/util/patch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	infrav1alpha1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1alpha1"
	infrav1 "sigs.k8s.io/cluster-api-provider-openstack/api/v1beta2"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/scope"
	"sigs.k8s.io/cluster-api-provider-openstack/pkg/utils/names"
)

const (
	networkUUID                   = "d412171b-9fd7-41c1-95a6-c24e5953974d"
	subnetUUID                    = "d2d8d98d-b234-477e-a547-868b7cb5d6a5"
	secondSubnetUUID              = "a1b2c3d4-e5f6-7890-abcd-ef1234567890"
	primarySubnetUUID             = "f9e8d7c6-b5a4-3210-fedc-ba9876543210"
	extraSecurityGroupUUID        = "514bb2d8-3390-4a3b-86a7-7864ba57b329"
	controlPlaneSecurityGroupUUID = "c9817a91-4821-42db-8367-2301002ab659"
	workerSecurityGroupUUID       = "9c6c0d28-03c9-436c-815d-58440ac2c1c8"
	serverGroupUUID               = "7b940d62-68ef-4e42-a76a-1a62e290509c"
	imageUUID                     = "ce96e584-7ebc-46d6-9e55-987d72e3806c"
	flavorUUID                    = "43b1c962-53ba-4690-b210-14e5a7651dbe"

	openStackMachineName = "test-openstack-machine"
	namespace            = "test-namespace"
	flavorName           = "test-flavor"
	sshKeyName           = "test-ssh-key"
	failureDomain        = "test-failure-domain"
	testInstanceID       = "test-instance-id-12345"
)

func TestRemoveAPIServerEndpointDisassociatesCAPOCreatedFloatingIP(t *testing.T) {
	g := NewWithT(t)
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	const (
		clusterResourceName = "test-cluster"
		floatingIP          = "192.168.111.0"
		floatingIPID        = "floating-ip-id"
	)
	mockScopeFactory := scope.NewMockScopeFactory(mockCtrl, "")
	mockScopeFactory.NetworkClient.EXPECT().ListFloatingIP(floatingips.ListOpts{FloatingIP: floatingIP}).Return([]floatingips.FloatingIP{{
		ID:          floatingIPID,
		FloatingIP:  floatingIP,
		Description: names.GetDescription(clusterResourceName),
		PortID:      "port-id",
	}}, nil)
	mockScopeFactory.NetworkClient.EXPECT().UpdateFloatingIP(floatingIPID, &floatingips.UpdateOpts{PortID: nil}).Return(nil, nil)
	mockScopeFactory.NetworkClient.EXPECT().GetFloatingIP(floatingIPID).Return(&floatingips.FloatingIP{Status: "DOWN"}, nil)

	openStackCluster := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ControlPlaneEndpoint: &clusterv1.APIEndpoint{Host: floatingIP, Port: 6443},
		},
	}
	err := removeAPIServerEndpoint(
		scope.NewWithLogger(mockScopeFactory, logr.Discard()),
		openStackCluster,
		&infrav1.OpenStackMachine{},
		clusterResourceName,
	)

	g.Expect(err).NotTo(HaveOccurred())
}

func TestOpenStackMachineSpecToOpenStackServerSpec(t *testing.T) {
	identityRef := infrav1.OpenStackIdentityReference{
		Name:      "foo",
		CloudName: "my-cloud",
	}
	openStackCluster := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	openStackClusterWithSubnet := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{
					ID: ptr.To(subnetUUID),
				},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	openStackClusterNoNetwork := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{
					ID: ptr.To(subnetUUID),
				},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
		},
	}
	openStackClusterNetworkWithoutID := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{
					ID: ptr.To(subnetUUID),
				},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: "",
				},
			},
		},
	}
	portOpts := []infrav1.PortOpts{
		{
			Network: &infrav1.NetworkParam{
				ID: ptr.To(openStackCluster.Status.Network.ID),
			},
			SecurityGroups: []infrav1.SecurityGroupParam{
				{
					ID: ptr.To(openStackCluster.Status.WorkerSecurityGroup.ID),
				},
			},
		},
	}
	portOptsWithAdditionalSecurityGroup := []infrav1.PortOpts{
		{
			Network: &infrav1.NetworkParam{
				ID: ptr.To(openStackCluster.Status.Network.ID),
			},
			SecurityGroups: []infrav1.SecurityGroupParam{
				{
					ID: ptr.To(openStackCluster.Status.WorkerSecurityGroup.ID),
				},
				{
					ID: ptr.To(extraSecurityGroupUUID),
				},
			},
		},
	}
	portOptsWithAdditionalSubnet := []infrav1.PortOpts{
		{
			Network: &infrav1.NetworkParam{
				ID: ptr.To(openStackCluster.Status.Network.ID),
			},
			SecurityGroups: []infrav1.SecurityGroupParam{
				{
					ID: ptr.To(openStackCluster.Status.WorkerSecurityGroup.ID),
				},
			},
			FixedIPs: []infrav1.FixedIP{
				{
					Subnet: &infrav1.SubnetParam{
						ID: ptr.To(subnetUUID),
					},
				},
			},
		},
	}
	openStackClusterWithMultipleSubnets := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{ID: ptr.To(subnetUUID)},
				{ID: ptr.To(secondSubnetUUID)},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	openStackClusterWithPrimarySubnet := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{ID: ptr.To(subnetUUID)},
				{ID: ptr.To(secondSubnetUUID)},
			},
			PrimarySubnet: &infrav1.SubnetParam{
				ID: ptr.To(primarySubnetUUID),
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	openStackClusterWithFailureDomainSubnets := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{ID: ptr.To(subnetUUID)},
				{ID: ptr.To(secondSubnetUUID)},
			},
			FailureDomainSubnets: []infrav1.FailureDomainSubnet{
				{FailureDomain: "dal-az", Subnet: infrav1.SubnetParam{ID: ptr.To(subnetUUID)}},
				{FailureDomain: "did-az", Subnet: infrav1.SubnetParam{ID: ptr.To(secondSubnetUUID)}},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	openStackClusterWithFailureDomainSubnetsOnly := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			FailureDomainSubnets: []infrav1.FailureDomainSubnet{
				{FailureDomain: "dal-az", Subnet: infrav1.SubnetParam{ID: ptr.To(subnetUUID)}},
				{FailureDomain: "did-az", Subnet: infrav1.SubnetParam{ID: ptr.To(secondSubnetUUID)}},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{
				ID: workerSecurityGroupUUID,
			},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{
					ID: networkUUID,
				},
			},
		},
	}
	portOptsWithMultipleSubnets := []infrav1.PortOpts{
		{
			Network: &infrav1.NetworkParam{
				ID: ptr.To(networkUUID),
			},
			SecurityGroups: []infrav1.SecurityGroupParam{
				{ID: ptr.To(workerSecurityGroupUUID)},
			},
			FixedIPs: []infrav1.FixedIP{
				{Subnet: &infrav1.SubnetParam{ID: ptr.To(subnetUUID)}},
				{Subnet: &infrav1.SubnetParam{ID: ptr.To(secondSubnetUUID)}},
			},
		},
	}
	portOptsWithPrimarySubnet := []infrav1.PortOpts{
		{
			Network: &infrav1.NetworkParam{
				ID: ptr.To(networkUUID),
			},
			SecurityGroups: []infrav1.SecurityGroupParam{
				{ID: ptr.To(workerSecurityGroupUUID)},
			},
			FixedIPs: []infrav1.FixedIP{
				{Subnet: &infrav1.SubnetParam{ID: ptr.To(primarySubnetUUID)}},
			},
		},
	}
	image := infrav1.ImageParam{Filter: &infrav1.ImageFilter{Name: ptr.To("my-image")}}
	tags := []string{"tag1", "tag2"}
	userData := &corev1.LocalObjectReference{Name: "server-data-secret"}
	tests := []struct {
		name          string
		cluster       *infrav1.OpenStackCluster
		failureDomain string
		spec          *infrav1.OpenStackMachineSpec
		want          *infrav1alpha1.OpenStackServerSpec
		wantErr       bool
	}{
		{
			name:    "Test a minimum OpenStackMachineSpec to OpenStackServerSpec conversion",
			cluster: openStackCluster,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOpts,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "Test an OpenStackMachineSpec to OpenStackServerSpec conversion with an additional security group",
			cluster: openStackCluster,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
				SecurityGroups: []infrav1.SecurityGroupParam{
					{
						ID: ptr.To(extraSecurityGroupUUID),
					},
				},
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOptsWithAdditionalSecurityGroup,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "Test a OpenStackMachineSpec to OpenStackServerSpec conversion with a specified subnet",
			cluster: openStackClusterWithSubnet,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOptsWithAdditionalSubnet,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "Test an OpenStackMachineSpec to OpenStackServerSpec conversion with flavor and flavorID specified",
			cluster: openStackCluster,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					ID: ptr.To(flavorUUID),
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				FlavorID:    ptr.To(flavorUUID),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOpts,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "Test an OpenStackMachineSpec to OpenStackServerSpec conversion with flavorID specified but not flavor",
			cluster: openStackCluster,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					ID: ptr.To(flavorUUID),
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				FlavorID:    ptr.To(flavorUUID),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOpts,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name: "Cluster network nil, machine defines port network and overrides SG",
			spec: &infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
				}},
				SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(extraSecurityGroupUUID)}},
			},
			cluster: openStackClusterNoNetwork,
			want: &infrav1alpha1.OpenStackServerSpec{
				IdentityRef: identityRef,
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{
						{ID: ptr.To(workerSecurityGroupUUID)},
						{ID: ptr.To(extraSecurityGroupUUID)},
					},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name: "Cluster network nil, machine defines port network and falls back to cluster SG",
			spec: &infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
				}},
			},
			cluster: openStackClusterNoNetwork,
			want: &infrav1alpha1.OpenStackServerSpec{
				IdentityRef: identityRef,
				Ports: []infrav1.PortOpts{{
					Network:        &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(workerSecurityGroupUUID)}},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "multiple subnets without primarySubnet: port gets all subnets as FixedIPs",
			cluster: openStackClusterWithMultipleSubnets,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOptsWithMultipleSubnets,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "primarySubnet set: port FixedIPs restricted to primarySubnet only",
			cluster: openStackClusterWithPrimarySubnet,
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				SSHKeyName:  sshKeyName,
				Ports:       portOptsWithPrimarySubnet,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:          "failure domain selects the matching subnet only",
			cluster:       openStackClusterWithFailureDomainSubnets,
			failureDomain: "did-az",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				AvailabilityZone: ptr.To("did-az"),
				Flavor:           ptr.To(flavorName),
				IdentityRef:      identityRef,
				Image:            image,
				SSHKeyName:       sshKeyName,
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{
						{ID: ptr.To(workerSecurityGroupUUID)},
					},
					FixedIPs: []infrav1.FixedIP{{
						Subnet: &infrav1.SubnetParam{ID: ptr.To(secondSubnetUUID)},
					}},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:          "failure domain not present in mapping returns an error",
			cluster:       openStackClusterWithFailureDomainSubnets,
			failureDomain: "nd2-az",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: image,
			},
			wantErr: true,
		},
		{
			name:          "mapped subnets without a legacy fallback require a machine failure domain",
			cluster:       openStackClusterWithFailureDomainSubnetsOnly,
			failureDomain: "",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: image,
			},
			wantErr: true,
		},
		{
			name:          "machine without failure domain uses the legacy subnet fallback",
			cluster:       openStackClusterWithFailureDomainSubnets,
			failureDomain: "",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: image,
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				Ports:       portOptsWithMultipleSubnets,
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name:    "explicit port does not require a machine failure domain",
			cluster: openStackClusterWithFailureDomainSubnets,
			spec: &infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
				}},
			},
			want: &infrav1alpha1.OpenStackServerSpec{
				IdentityRef: identityRef,
				Ports: []infrav1.PortOpts{{
					Network:        &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(workerSecurityGroupUUID)}},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name: "Error case: no cluster network and no machine ports",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image:      image,
				SSHKeyName: sshKeyName,
				// No ports defined
			},
			cluster: openStackClusterNoNetwork,
			want:    nil,
			wantErr: true,
		},
		{
			name: "Empty cluster network ID, machine defines explicit ports",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: image,
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
				}},
			},
			cluster: openStackClusterNetworkWithoutID,
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				Ports: []infrav1.PortOpts{{
					Network:        &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(workerSecurityGroupUUID)}},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
		{
			name: "Explicit port with disablePortSecurity",
			spec: &infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: image,
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					ResolvedPortSpecFields: infrav1.ResolvedPortSpecFields{
						EnablePortSecurity: ptr.To(false),
					},
				}},
			},
			cluster: openStackClusterNetworkWithoutID,
			want: &infrav1alpha1.OpenStackServerSpec{
				Flavor:      ptr.To(flavorName),
				IdentityRef: identityRef,
				Image:       image,
				Ports: []infrav1.PortOpts{{
					Network:        &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: nil,
					ResolvedPortSpecFields: infrav1.ResolvedPortSpecFields{
						EnablePortSecurity: ptr.To(false),
					},
				}},
				Tags:        tags,
				UserDataRef: userData,
			},
		},
	}
	for i := range tests {
		tt := tests[i]
		t.Run(tt.name, func(t *testing.T) {
			spec, err := openStackMachineSpecToOpenStackServerSpec(tt.spec, identityRef, tags, tt.failureDomain, userData, &openStackCluster.Status.WorkerSecurityGroup.ID, tt.cluster)
			if (err != nil) != tt.wantErr {
				t.Errorf("openStackMachineSpecToOpenStackServerSpec() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && !reflect.DeepEqual(spec, tt.want) {
				t.Errorf("openStackMachineSpecToOpenStackServerSpec() got = %+v, want %+v", spec, tt.want)
			}
		})
	}
}

// TestOpenStackMachineSpecToOpenStackServerSpecDoesNotMutateInput verifies that the conversion
// never modifies the OpenStackMachineSpec it is given. The spec is the baseline of the
// patch helper in the OpenStackMachine reconciler, so any in-place mutation (e.g. injecting
// the default security group into a port) ends up in the deferred patch of the OpenStackMachine
// and is rejected by the spec immutability webhook.
func TestOpenStackMachineSpecToOpenStackServerSpecDoesNotMutateInput(t *testing.T) {
	identityRef := infrav1.OpenStackIdentityReference{
		Name:      "foo",
		CloudName: "my-cloud",
	}
	openStackCluster := &infrav1.OpenStackCluster{
		Spec: infrav1.OpenStackClusterSpec{
			ManagedSecurityGroups: &infrav1.ManagedSecurityGroups{},
			Subnets: []infrav1.SubnetParam{
				{ID: ptr.To(subnetUUID)},
			},
		},
		Status: infrav1.OpenStackClusterStatus{
			WorkerSecurityGroup: &infrav1.SecurityGroupStatus{ID: workerSecurityGroupUUID},
			Network: &infrav1.NetworkStatusWithSubnets{
				NetworkStatus: infrav1.NetworkStatus{ID: networkUUID},
			},
		},
	}
	userData := &corev1.LocalObjectReference{Name: "bootstrap-data"}

	tests := []struct {
		name string
		spec infrav1.OpenStackMachineSpec
		// wantPortSecurityGroups are the expected security group IDs of each port in the output.
		wantPortSecurityGroups [][]string
	}{
		{
			name: "explicit port with network and subnet, no security groups",
			spec: infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					FixedIPs: []infrav1.FixedIP{{
						Subnet: &infrav1.SubnetParam{ID: ptr.To(subnetUUID)},
					}},
				}},
			},
			wantPortSecurityGroups: [][]string{{workerSecurityGroupUUID}},
		},
		{
			name: "multiple explicit ports, no security groups",
			spec: infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{
					{Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)}},
					{Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)}},
				},
			},
			wantPortSecurityGroups: [][]string{{workerSecurityGroupUUID}, {workerSecurityGroupUUID}},
		},
		{
			name: "explicit port without network gets the default network injected",
			spec: infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{}},
			},
			wantPortSecurityGroups: [][]string{{workerSecurityGroupUUID}},
		},
		{
			name: "machine level security groups are appended to the port",
			spec: infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network: &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
				}},
				SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(extraSecurityGroupUUID)}},
			},
			wantPortSecurityGroups: [][]string{{workerSecurityGroupUUID, extraSecurityGroupUUID}},
		},
		{
			name: "port with its own security groups plus machine level security groups",
			spec: infrav1.OpenStackMachineSpec{
				Ports: []infrav1.PortOpts{{
					Network:        &infrav1.NetworkParam{ID: ptr.To(networkUUID)},
					SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(controlPlaneSecurityGroupUUID)}},
				}},
				SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(extraSecurityGroupUUID)}},
			},
			wantPortSecurityGroups: [][]string{{controlPlaneSecurityGroupUUID, extraSecurityGroupUUID}},
		},
		{
			name: "no ports gets a single default port",
			spec: infrav1.OpenStackMachineSpec{
				SecurityGroups: []infrav1.SecurityGroupParam{{ID: ptr.To(extraSecurityGroupUUID)}},
			},
			wantPortSecurityGroups: [][]string{{workerSecurityGroupUUID, extraSecurityGroupUUID}},
		},
	}

	for i := range tests {
		tt := tests[i]
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			input := tt.spec.DeepCopy()
			original := input.DeepCopy()

			convert := func() *infrav1alpha1.OpenStackServerSpec {
				serverSpec, err := openStackMachineSpecToOpenStackServerSpec(input, identityRef, nil, "", userData, ptr.To(workerSecurityGroupUUID), openStackCluster)
				g.Expect(err).ToNot(HaveOccurred())
				return serverSpec
			}

			first := convert()

			// The input must be untouched.
			g.Expect(input).To(Equal(original), "conversion must not modify the OpenStackMachineSpec it is given")

			// The output must still contain the expected defaults.
			g.Expect(first.Ports).To(HaveLen(len(tt.wantPortSecurityGroups)))
			for idx, want := range tt.wantPortSecurityGroups {
				got := make([]string, 0, len(first.Ports[idx].SecurityGroups))
				for _, sg := range first.Ports[idx].SecurityGroups {
					got = append(got, ptr.Deref(sg.ID, ""))
				}
				g.Expect(got).To(Equal(want), "unexpected security groups on port %d", idx)
				g.Expect(first.Ports[idx].Network).ToNot(BeNil(), "port %d must have a network", idx)
			}

			// Converting again must give the same result: defaults must not accumulate.
			second := convert()
			g.Expect(second).To(Equal(first), "repeated conversion must be idempotent")
			g.Expect(input).To(Equal(original), "repeated conversion must not modify the OpenStackMachineSpec it is given")

			// Mutating the output must not leak into the input either.
			for idx := range first.Ports {
				first.Ports[idx].SecurityGroups = append(first.Ports[idx].SecurityGroups, infrav1.SecurityGroupParam{ID: ptr.To("mutated")})
			}
			g.Expect(input).To(Equal(original), "output must not share memory with the input")
		})
	}
}

func TestGetPortIDs(t *testing.T) {
	tests := []struct {
		name  string
		ports []infrav1.PortStatus
		want  []string
	}{
		{
			name:  "Empty ports",
			ports: []infrav1.PortStatus{},
			want:  []string{},
		},
		{
			name: "Single port",
			ports: []infrav1.PortStatus{
				{ID: "port1"},
			},
			want: []string{"port1"},
		},
		{
			name: "Multiple ports",
			ports: []infrav1.PortStatus{
				{ID: "port1"},
				{ID: "port2"},
				{ID: "port3"},
			},
			want: []string{"port1", "port2", "port3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := GetPortIDs(tt.ports)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GetPortIDs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReconcileMachineState(t *testing.T) { //nolint:gocyclo,cyclop // this is test code
	tests := []struct {
		name                            string
		instanceState                   *infrav1.InstanceState
		serverConditions                []metav1.Condition
		expectRequeue                   bool
		expectRequeueAfter              bool
		expectedInstanceReadyCondition  *metav1.Condition
		expectedReadyCondition          *metav1.Condition
		expectInitializationProvisioned bool
	}{
		{
			name:          "Nil InstanceState with DependencyFailed condition propagates error to machine",
			instanceState: nil,
			serverConditions: []metav1.Condition{
				{
					Type:    infrav1.InstanceReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  infrav1.DependencyFailedReason,
					Message: "Failed to resolve server spec: image not found",
				},
			},
			expectRequeue: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:    infrav1.InstanceReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.DependencyFailedReason,
				Message: "Failed to resolve server spec: image not found",
			},
			expectedReadyCondition: &metav1.Condition{
				Type:    clusterv1.ReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.DependencyFailedReason,
				Message: "Failed to resolve server spec: image not found",
			},
		},
		{
			name:          "Nil InstanceState with InstanceNotReady condition propagates info to machine",
			instanceState: nil,
			serverConditions: []metav1.Condition{
				{
					Type:    infrav1.InstanceReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  infrav1.InstanceNotReadyReason,
					Message: "Waiting for dependencies",
				},
			},
			expectRequeue: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:    infrav1.InstanceReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceNotReadyReason,
				Message: "Waiting for dependencies",
			},
			expectedReadyCondition: &metav1.Condition{
				Type:    clusterv1.ReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceNotReadyReason,
				Message: "Waiting for dependencies",
			},
		},
		{
			name:          "Nil InstanceState with no server condition sets default waiting conditions",
			instanceState: nil,
			expectRequeue: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:    infrav1.InstanceReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceNotReadyReason,
				Message: "Waiting for instance to be created",
			},
			expectedReadyCondition: &metav1.Condition{
				Type:    clusterv1.ReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceNotReadyReason,
				Message: "Waiting for instance to be created",
			},
		},
		{
			name:          "Instance state ACTIVE sets conditions to True and initialization.provisioned",
			instanceState: ptr.To(infrav1.InstanceStateActive),
			expectRequeue: false,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:   infrav1.InstanceReadyCondition,
				Status: metav1.ConditionTrue,
			},
			expectedReadyCondition: &metav1.Condition{
				Type:   clusterv1.ReadyCondition,
				Status: metav1.ConditionTrue,
			},
			expectInitializationProvisioned: true,
		},
		{
			name:               "Instance state ERROR sets conditions to False",
			instanceState:      ptr.To(infrav1.InstanceStateError),
			expectRequeue:      true,
			expectRequeueAfter: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:   infrav1.InstanceReadyCondition,
				Status: metav1.ConditionFalse,
				Reason: infrav1.InstanceStateErrorReason,
			},
			expectedReadyCondition: &metav1.Condition{
				Type:   clusterv1.ReadyCondition,
				Status: metav1.ConditionFalse,
				Reason: infrav1.InstanceStateErrorReason,
			},
		},
		{
			name:          "Instance state ERROR propagates error message from server condition",
			instanceState: ptr.To(infrav1.InstanceStateError),
			serverConditions: []metav1.Condition{
				{
					Type:    infrav1.InstanceReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  infrav1.InstanceStateErrorReason,
					Message: "Server entered ERROR state: No valid host was found",
				},
			},
			expectRequeue:      true,
			expectRequeueAfter: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:    infrav1.InstanceReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceStateErrorReason,
				Message: "Server entered ERROR state: No valid host was found",
			},
			expectedReadyCondition: &metav1.Condition{
				Type:    clusterv1.ReadyCondition,
				Status:  metav1.ConditionFalse,
				Reason:  infrav1.InstanceStateErrorReason,
				Message: "Server entered ERROR state: No valid host was found",
			},
		},
		{
			name:          "Instance state DELETED sets conditions to False",
			instanceState: ptr.To(infrav1.InstanceStateDeleted),
			expectRequeue: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:   infrav1.InstanceReadyCondition,
				Status: metav1.ConditionFalse,
				Reason: infrav1.InstanceDeletedReason,
			},
			expectedReadyCondition: &metav1.Condition{
				Type:   clusterv1.ReadyCondition,
				Status: metav1.ConditionFalse,
				Reason: infrav1.InstanceDeletedReason,
			},
		},
		{
			name:          "Instance state BUILD sets ReadyCondition to False",
			instanceState: ptr.To(infrav1.InstanceStateBuild),
			expectRequeue: true,
			expectedReadyCondition: &metav1.Condition{
				Type:   clusterv1.ReadyCondition,
				Status: metav1.ConditionFalse,
				Reason: infrav1.InstanceNotReadyReason,
			},
		},
		{
			name:          "Instance state SHUTOFF sets conditions to Unknown",
			instanceState: ptr.To(infrav1.InstanceStateShutoff),
			expectRequeue: true,
			expectedInstanceReadyCondition: &metav1.Condition{
				Type:   infrav1.InstanceReadyCondition,
				Status: metav1.ConditionUnknown,
				Reason: infrav1.InstanceNotReadyReason,
			},
			expectedReadyCondition: &metav1.Condition{
				Type:   clusterv1.ReadyCondition,
				Status: metav1.ConditionUnknown,
				Reason: infrav1.InstanceNotReadyReason,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			openStackMachine := &infrav1.OpenStackMachine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      openStackMachineName,
					Namespace: namespace,
				},
				Spec: infrav1.OpenStackMachineSpec{
					Flavor: infrav1.FlavorParam{
						Filter: &infrav1.FlavorFilter{
							Name: ptr.To(flavorName),
						},
					},
					Image: infrav1.ImageParam{
						Filter: &infrav1.ImageFilter{
							Name: ptr.To("test-image"),
						},
					},
				},
			}

			machine := &clusterv1.Machine{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-machine",
					Namespace: namespace,
				},
			}
			openStackServer := &infrav1alpha1.OpenStackServer{
				ObjectMeta: metav1.ObjectMeta{
					Name:      openStackMachineName,
					Namespace: namespace,
				},
				Status: infrav1alpha1.OpenStackServerStatus{
					InstanceID:    ptr.To(testInstanceID),
					InstanceState: tt.instanceState,
				},
			}

			// Set any pre-existing conditions on the OpenStackServer
			openStackServer.Status.Conditions = tt.serverConditions

			r := &OpenStackMachineReconciler{}
			result := r.reconcileMachineState(scope.NewWithLogger(nil, logr.Discard()), openStackMachine, machine, openStackServer)

			// Check requeue
			if tt.expectRequeue && result == nil {
				t.Errorf("expected requeue result, got nil")
			}
			if !tt.expectRequeue && result != nil {
				t.Errorf("expected no requeue, got %v", result)
			}
			if tt.expectRequeueAfter {
				if result == nil || result.RequeueAfter != waitForInstanceBecomeActiveToReconcile {
					t.Errorf("expected RequeueAfter %v, got %v", waitForInstanceBecomeActiveToReconcile, result)
				}
			}

			// Check InstanceReadyCondition
			if tt.expectedInstanceReadyCondition != nil {
				condition := conditions.Get(openStackMachine, tt.expectedInstanceReadyCondition.Type)
				if condition == nil {
					t.Errorf("expected %s condition to be set", tt.expectedInstanceReadyCondition.Type)
				} else {
					if condition.Status != tt.expectedInstanceReadyCondition.Status {
						t.Errorf("expected %s status %s, got %s", tt.expectedInstanceReadyCondition.Type, tt.expectedInstanceReadyCondition.Status, condition.Status)
					}
					if tt.expectedInstanceReadyCondition.Reason != "" && condition.Reason != tt.expectedInstanceReadyCondition.Reason {
						t.Errorf("expected %s reason %s, got %s", tt.expectedInstanceReadyCondition.Type, tt.expectedInstanceReadyCondition.Reason, condition.Reason)
					}
					if tt.expectedInstanceReadyCondition.Message != "" && condition.Message != tt.expectedInstanceReadyCondition.Message {
						t.Errorf("expected %s message %q, got %q", tt.expectedInstanceReadyCondition.Type, tt.expectedInstanceReadyCondition.Message, condition.Message)
					}
				}
			}

			// Check ReadyCondition
			if tt.expectedReadyCondition != nil {
				condition := conditions.Get(openStackMachine, tt.expectedReadyCondition.Type)
				if condition == nil {
					t.Errorf("expected %s condition to be set", tt.expectedReadyCondition.Type)
				} else {
					if condition.Status != tt.expectedReadyCondition.Status {
						t.Errorf("expected %s status %s, got %s", tt.expectedReadyCondition.Type, tt.expectedReadyCondition.Status, condition.Status)
					}
					if tt.expectedReadyCondition.Reason != "" && condition.Reason != tt.expectedReadyCondition.Reason {
						t.Errorf("expected %s reason %s, got %s", tt.expectedReadyCondition.Type, tt.expectedReadyCondition.Reason, condition.Reason)
					}
					if tt.expectedReadyCondition.Message != "" && condition.Message != tt.expectedReadyCondition.Message {
						t.Errorf("expected %s message %q, got %q", tt.expectedReadyCondition.Type, tt.expectedReadyCondition.Message, condition.Message)
					}
				}
			}

			// Check initialization.provisioned
			if tt.expectInitializationProvisioned {
				if openStackMachine.Status.Initialization == nil || !openStackMachine.Status.Initialization.Provisioned {
					t.Errorf("expected Initialization.Provisioned to be true")
				}
			}

			// Note: v1beta2 doesn't have FailureReason/FailureMessage fields
			// Failures are now communicated via conditions only
			// So we skip the failure field checks for v1beta2
		})
	}
}

func TestOpenStackServerStatusReportable_MachineRecoversFromError(t *testing.T) {
	g := NewGomegaWithT(t)

	errorServer := &infrav1alpha1.OpenStackServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      openStackMachineName,
			Namespace: namespace,
		},
		Status: infrav1alpha1.OpenStackServerStatus{
			Ready:         false,
			InstanceID:    ptr.To(testInstanceID),
			InstanceState: ptr.To(infrav1.InstanceStateError),
			Conditions: []metav1.Condition{
				{
					Type:    infrav1.InstanceReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  infrav1.InstanceStateErrorReason,
					Message: "Instance is in ERROR state",
				},
			},
		},
	}

	recoveredServer := errorServer.DeepCopy()
	recoveredServer.Status.Ready = true
	recoveredServer.Status.InstanceState = ptr.To(infrav1.InstanceStateActive)
	recoveredServer.Status.Conditions = []metav1.Condition{
		{
			Type:   infrav1.InstanceReadyCondition,
			Status: metav1.ConditionTrue,
			Reason: infrav1.ReadyConditionReason,
		},
	}

	pred := OpenStackServerStatusReportable(logr.Discard())
	g.Expect(pred.Update(event.UpdateEvent{ObjectOld: errorServer, ObjectNew: recoveredServer})).To(BeTrue())

	openStackMachine := &infrav1.OpenStackMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      openStackMachineName,
			Namespace: namespace,
		},
		Spec: infrav1.OpenStackMachineSpec{
			Flavor: infrav1.FlavorParam{
				Filter: &infrav1.FlavorFilter{
					Name: ptr.To(flavorName),
				},
			},
			Image: infrav1.ImageParam{
				Filter: &infrav1.ImageFilter{
					Name: ptr.To("test-image"),
				},
			},
		},
	}
	conditions.Set(openStackMachine, metav1.Condition{
		Type:    infrav1.InstanceReadyCondition,
		Status:  metav1.ConditionFalse,
		Reason:  infrav1.InstanceStateErrorReason,
		Message: "Instance is in ERROR state",
	})
	conditions.Set(openStackMachine, metav1.Condition{
		Type:    clusterv1.ReadyCondition,
		Status:  metav1.ConditionFalse,
		Reason:  infrav1.InstanceStateErrorReason,
		Message: "Instance is in ERROR state",
	})

	machine := &clusterv1.Machine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-machine",
			Namespace: namespace,
		},
	}

	r := &OpenStackMachineReconciler{}
	result := r.reconcileMachineState(scope.NewWithLogger(nil, logr.Discard()), openStackMachine, machine, recoveredServer)

	g.Expect(result).To(BeNil())
	g.Expect(conditions.Get(openStackMachine, clusterv1.ReadyCondition)).ToNot(BeNil())
	g.Expect(conditions.Get(openStackMachine, clusterv1.ReadyCondition).Status).To(Equal(metav1.ConditionTrue))
	g.Expect(conditions.Get(openStackMachine, infrav1.InstanceReadyCondition)).ToNot(BeNil())
	g.Expect(conditions.Get(openStackMachine, infrav1.InstanceReadyCondition).Status).To(Equal(metav1.ConditionTrue))
}

var _ = Describe("OpenStackMachine controller", func() {
	var (
		testMachine        *infrav1.OpenStackMachine
		capiMachine        *clusterv1.Machine
		capiCluster        *clusterv1.Cluster
		testCluster        *infrav1.OpenStackCluster
		testNamespace      string
		machineReconciler  *OpenStackMachineReconciler
		machineMockCtrl    *gomock.Controller
		machineMockFactory *scope.MockScopeFactory
		testNum            int
	)

	testClusterName := "test-cluster"
	testMachineName := "test-machine"
	capiMachineName := "capi-machine"

	BeforeEach(func() {
		ctx = context.TODO()
		testNum++
		testNamespace = fmt.Sprintf("machine-test-%d", testNum)

		testCluster = &infrav1.OpenStackCluster{
			TypeMeta: metav1.TypeMeta{
				APIVersion: infrav1.SchemeGroupVersion.Group + "/" + infrav1.SchemeGroupVersion.Version,
				Kind:       "OpenStackCluster",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      testClusterName,
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: clusterv1.GroupVersion.Group + "/" + clusterv1.GroupVersion.Version,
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
			Status: infrav1.OpenStackClusterStatus{},
		}

		capiCluster = &clusterv1.Cluster{
			TypeMeta: metav1.TypeMeta{
				APIVersion: clusterv1.GroupVersion.Group + "/" + clusterv1.GroupVersion.Version,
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
					Name:     testClusterName,
				},
			},
		}

		capiMachine = &clusterv1.Machine{
			TypeMeta: metav1.TypeMeta{
				APIVersion: clusterv1.GroupVersion.Group + "/" + clusterv1.GroupVersion.Version,
				Kind:       "Machine",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      capiMachineName,
				Namespace: testNamespace,
				Labels: map[string]string{
					clusterv1.ClusterNameLabel: capiClusterName,
				},
			},
		}

		testMachine = &infrav1.OpenStackMachine{
			TypeMeta: metav1.TypeMeta{
				APIVersion: infrav1.SchemeGroupVersion.Group + "/" + infrav1.SchemeGroupVersion.Version,
				Kind:       "OpenStackMachine",
			},
			ObjectMeta: metav1.ObjectMeta{
				Name:      testMachineName,
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: clusterv1.GroupVersion.Group + "/" + clusterv1.GroupVersion.Version,
						Kind:       "Machine",
						Name:       capiMachineName,
						UID:        types.UID("machine-uid"),
					},
				},
			},
			Spec: infrav1.OpenStackMachineSpec{
				Flavor: infrav1.FlavorParam{
					Filter: &infrav1.FlavorFilter{
						Name: ptr.To(flavorName),
					},
				},
				Image: infrav1.ImageParam{
					Filter: &infrav1.ImageFilter{
						Name: ptr.To("test-image"),
					},
				},
			},
		}

		input := framework.CreateNamespaceInput{
			Creator: k8sClient,
			Name:    testNamespace,
		}
		framework.CreateNamespace(ctx, input)

		machineMockCtrl = gomock.NewController(GinkgoT())
		machineMockFactory = scope.NewMockScopeFactory(machineMockCtrl, "")
		machineReconciler = &OpenStackMachineReconciler{
			Client:       k8sClient,
			ScopeFactory: machineMockFactory,
		}
	})

	AfterEach(func() {
		orphan := metav1.DeletePropagationOrphan
		deleteOptions := client.DeleteOptions{
			PropagationPolicy: &orphan,
		}

		// Remove finalizers and delete openstackmachine
		patchHelper, err := patch.NewHelper(testMachine, k8sClient)
		Expect(err).To(BeNil())
		testMachine.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, testMachine)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, testMachine, &deleteOptions)
		Expect(err).To(BeNil())

		// Remove finalizers and delete openstackcluster
		patchHelper, err = patch.NewHelper(testCluster, k8sClient)
		Expect(err).To(BeNil())
		testCluster.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, testCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, testCluster, &deleteOptions)
		Expect(err).To(BeNil())

		// Remove finalizers and delete cluster
		patchHelper, err = patch.NewHelper(capiCluster, k8sClient)
		Expect(err).To(BeNil())
		capiCluster.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, capiCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, capiCluster, &deleteOptions)
		Expect(err).To(BeNil())

		// Remove finalizers and delete machine
		patchHelper, err = patch.NewHelper(capiMachine, k8sClient)
		Expect(err).To(BeNil())
		capiMachine.SetFinalizers([]string{})
		err = patchHelper.Patch(ctx, capiMachine)
		Expect(err).To(BeNil())
		err = k8sClient.Delete(ctx, capiMachine, &deleteOptions)
		Expect(err).To(BeNil())
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when credentials secret is missing", func() {
		testMachine.SetName("missing-machine-credentials")
		testMachine.Spec.IdentityRef = &infrav1.OpenStackIdentityReference{
			Type:      "Secret",
			Name:      "non-existent-secret",
			CloudName: "openstack",
		}

		err := k8sClient.Create(ctx, capiCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, capiMachine)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testMachine)
		Expect(err).To(BeNil())

		credentialsErr := fmt.Errorf("secret not found: non-existent-secret")
		machineMockFactory.SetClientScopeCreateError(credentialsErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testMachine.Name,
				Namespace: testMachine.Namespace,
			},
		}
		result, err := reconcileUntilNoRequeue(ctx, machineReconciler, req)

		Expect(err).To(MatchError(credentialsErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachine to verify the condition was set
		updatedMachine := &infrav1.OpenStackMachine{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testMachine.Name, Namespace: testMachine.Namespace}, updatedMachine)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedMachine, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedMachine, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})

	It("should set OpenStackAuthenticationSucceededCondition to False when namespace is denied access to ClusterIdentity", func() {
		testMachine.SetName("identity-access-denied-machine")
		testMachine.Spec.IdentityRef = &infrav1.OpenStackIdentityReference{
			Type:      "ClusterIdentity",
			Name:      "test-cluster-identity",
			CloudName: "openstack",
		}

		err := k8sClient.Create(ctx, capiCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testCluster)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, capiMachine)
		Expect(err).To(BeNil())
		err = k8sClient.Create(ctx, testMachine)
		Expect(err).To(BeNil())

		identityAccessErr := &scope.IdentityAccessDeniedError{
			IdentityName:       "test-cluster-identity",
			RequesterNamespace: testNamespace,
		}
		machineMockFactory.SetClientScopeCreateError(identityAccessErr)

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testMachine.Name,
				Namespace: testMachine.Namespace,
			},
		}
		result, err := reconcileUntilNoRequeue(ctx, machineReconciler, req)

		Expect(err).To(MatchError(identityAccessErr))
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachine to verify the condition was set
		updatedMachine := &infrav1.OpenStackMachine{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testMachine.Name, Namespace: testMachine.Namespace}, updatedMachine)).To(Succeed())

		// Verify OpenStackAuthenticationSucceededCondition is set to False
		Expect(conditions.IsFalse(updatedMachine, infrav1.OpenStackAuthenticationSucceeded)).To(BeTrue())
		condition := conditions.Get(updatedMachine, infrav1.OpenStackAuthenticationSucceeded)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Reason).To(Equal(infrav1.OpenStackAuthenticationFailedReason))
		Expect(condition.Message).To(ContainSubstring("Failed to create OpenStack client scope"))
	})

	It("should stop reconciling and set the paused condition when the cluster is paused", func() {
		ctx := logr.NewContext(ctx, GinkgoLogr)

		capiCluster.Spec.Paused = new(true)
		Expect(k8sClient.Create(ctx, capiCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, capiMachine)).To(BeNil())
		Expect(k8sClient.Create(ctx, testMachine)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testMachine.Name,
				Namespace: testMachine.Namespace,
			},
		}
		result, err := machineReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachine to verify the condition was set
		updatedMachine := &infrav1.OpenStackMachine{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testMachine.Name, Namespace: testMachine.Namespace}, updatedMachine)).To(BeNil())

		condition := conditions.Get(updatedMachine, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Message).To(ContainSubstring("Cluster spec.paused is set to true"))
	})

	It("should stop reconciling and set the paused condition when the openstack machine has the paused annotation", func() {
		ctx := logr.NewContext(ctx, GinkgoLogr)

		Expect(k8sClient.Create(ctx, capiCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, capiMachine)).To(BeNil())

		if testMachine.Annotations == nil {
			testMachine.Annotations = map[string]string{}
		}
		testMachine.Annotations[clusterv1.PausedAnnotation] = ""

		Expect(k8sClient.Create(ctx, testMachine)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testMachine.Name,
				Namespace: testMachine.Namespace,
			},
		}
		result, err := machineReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result).To(Equal(reconcile.Result{}))

		// Fetch the updated OpenStackMachine to verify the condition was set
		updatedMachine := &infrav1.OpenStackMachine{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testMachine.Name, Namespace: testMachine.Namespace}, updatedMachine)).To(BeNil())

		condition := conditions.Get(updatedMachine, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Message).To(ContainSubstring("has the cluster.x-k8s.io/paused annotation"))
	})

	It("should set the paused condition with NotPaused when cluster or OpenStackMachine is not paused", func() {
		ctx := logr.NewContext(ctx, GinkgoLogr)

		Expect(k8sClient.Create(ctx, capiCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, testCluster)).To(BeNil())
		Expect(k8sClient.Create(ctx, capiMachine)).To(BeNil())
		Expect(k8sClient.Create(ctx, testMachine)).To(BeNil())

		req := reconcile.Request{
			NamespacedName: client.ObjectKey{
				Name:      testMachine.Name,
				Namespace: testMachine.Namespace,
			},
		}
		result, err := machineReconciler.Reconcile(ctx, req)
		Expect(err).To(BeNil())
		Expect(result.RequeueAfter).NotTo(BeZero())

		// Fetch the updated OpenStackMachine to verify the condition was set
		updatedMachine := &infrav1.OpenStackMachine{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: testMachine.Name, Namespace: testMachine.Namespace}, updatedMachine)).To(BeNil())

		condition := conditions.Get(updatedMachine, clusterv1.PausedCondition)
		Expect(condition).ToNot(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal(clusterv1.NotPausedReason))
	})
})
