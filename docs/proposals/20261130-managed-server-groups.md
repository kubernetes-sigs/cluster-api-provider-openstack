# Reference ORC-managed server groups from OpenStackMachines

## Metadata

* Authors: @winiciusallan
* Reviewers: CAPO maintainers
* Status: Proposed
* Creation Date: 2026-11-30

## Summary

OpenStack server groups is an API which provides a mechanism to
indicate locality of virtual machines within a same group. You can
specify whether machines should be collocated in the same host or
spread on different ones.

It is already possible to point an OpenStackMachine at an existing
server group. This proposal lets users declare the server group itself
as an ORC `ServerGroup` object, next to the rest of the cluster
manifests, and reference it from CAPO.


## Motivation

Operators often want control over where cluster nodes land. Spreading
nodes across hosts means a single hypervisor failure doesn't take down
several of them, which matters most for control plane nodes. Keeping
nodes on the same host does the opposite and lowers network latency
between them. OpenStack server groups cover both cases.

Currently, it is possible to specify a server group to a given
OpenStackMachine, but the operator needs to create that resource ahead
of time directly in the OpenStack cloud, and it can't be managed by
the Kubernetes native API.

### Goals

* Let CAPO machines reference server groups managed by ORC.
* Preserve the current behavior of specifying a server group ID or
  search by name.

### Non-Goals

* Manage the lifecycle of server groups created outside Kubernetes.
  Those keep working through `id` or `filter`.
* Tie the ORC `ServerGroup` lifecycle to the Cluster. Creating and
  deleting it is up to the user.
* Define a new CRD for server groups.
* Implement a new controller for server groups.

## User Stories

* As an operator, I want to choose the server group policy, and its
  rules, for my control plane and worker nodes.

* As an operator, I want to declare server groups in Kubernetes
  alongside my cluster manifests instead of creating them by hand in
  OpenStack.

* As an existing CAPO user, I want current clusters and manifests to
  keep working with server group `ID` or `name` as filters.

## Proposal

Add a new field under the `ServerGroupParam` struct which is a
reference to an ORC [ServerGroup](https://github.com/k-orc/openstack-resource-controller/blob/09d7e5844dddf1377d402543d6b82db0cd32d6ff/api/v1alpha1/servergroup_types.go).

```go
// ServerGroupParam specifies an OpenStack server group. It may be specified by ID, filter, or a
// reference to an ORC ServerGroup, but only one of them.
// +kubebuilder:validation:MaxProperties:=1
// +kubebuilder:validation:MinProperties:=1
type ServerGroupParam struct {
	// id is the ID of the server group to use.
	// +kubebuilder:validation:Format:=uuid
	// +optional
	ID optional.String `json:"id,omitempty"`

	// filter specifies a query to select an OpenStack server group. If provided, it cannot be empty.
	// +optional
	Filter *ServerGroupFilter `json:"filter,omitempty"`

	// serverGroupRef is a reference to an ORC ServerGroup in the same namespace
	// as the referring object.
	// +optional
	ServerGroupRef *ResourceReference `json:"serverGroupRef,omitempty"`
}
```

* The referenced ORC `ServerGroup` must live in the same namespace as
  the machine. CAPO uses its ID once ORC reports it as Available.

* If the ORC object doesn't exist yet, or isn't Available, the server
  is not created. The machine waits and its condition says it is
  waiting on `ServerGroup`.

* Nova doesn't allow moving an existing server to another server
  group, so CAPO never touches servers that already exist. Since
  `OpenStackMachineTemplate.spec.template.spec` is immutable, using a
  different server group means creating a new template and rolling
  out the machines, as with any other template change.

* The ORC `ServerGroup` spec is immutable too. Changing the policy or
  rules means creating a new ORC object and doing the same rollout.

* Once resolved, the server group ID is stored in the OpenStackServer
  status and CAPO doesn't look at the ORC object again for that
  server.

## API Changes

The change is additive:

```yaml
apiVersion: infrastructure.cluster.x-k8s.io/v1beta2
kind: OpenStackMachineTemplate
metadata:
  name: foo-control-plane
spec:
  template:
    spec:
      flavor:
        filter:
          name: m1.medium
      image:
        filter:
          name: cirros
      serverGroup:
        serverGroupRef:
          name: cp-server-group
```

No new status fields are required. As today, the resolved ID is
stored in the OpenStackServer `status.resolved.serverGroupID`.

## Conversion

`serverGroupRef` is introduced only in `v1beta2`. No field is added to
`v1beta1`.

`v1beta1` is still served and `v1beta2` is the storage version, so a
`v1beta2`-only field is lost when an object is read through `v1beta1`.
CAPO already handles this for the template `metadata` field in
`OpenStackClusterTemplate`, and this proposal follows the same
approach:

* `ServerGroupParam` is converted by generated code today. Once the
  new field exists, conversion-gen no longer generates the
  `v1beta2` to `v1beta1` function, so it has to be written by hand.
  It copies `id` and `filter` and drops `serverGroupRef`.
* If `serverGroupRef` is the only thing set, the `v1beta1`
  `serverGroup` is left nil instead of becoming an empty object.
  This is handled in the existing hand-written
  `OpenStackMachineSpec` conversion.
* `ConvertFrom` stores the `v1beta2` object in the conversion data
  annotation, and `ConvertTo` restores `serverGroupRef` from it. It
  is only restored when the `v1beta1` object still has no server
  group, so a `v1beta1` client that sets one explicitly wins.

This applies to OpenStackMachine and OpenStackMachineTemplate, and to
OpenStackCluster and OpenStackClusterTemplate through the bastion.
OpenStackServer is `v1alpha1` only and uses the `v1beta2` type
directly, so it needs no conversion.

Since the OpenStackMachine and OpenStackMachineTemplate specs are
immutable, a `v1beta1` client that drops the field and writes the
object back gets rejected by the webhook. Without the restore, the
bastion is the case where the field could actually be lost, because
the OpenStackCluster spec can change.

## Controller Design

ORC does the heavy lifting: it creates the server group in OpenStack
and reports its ID. CAPO only needs to read it, following the same
pattern already used for `imageRef`.

* `OpenStackServerSpec.ServerGroup` already reuses
  `ServerGroupParam`, and the OpenStackMachine controller copies it
  as is. The new field reaches the OpenStackServer, and the bastion,
  without changes to the machine controller.

* `GetServerGroupID` gets a third case for `ServerGroupRef`, written
  like `getImageIDByReference`. It takes a k8s client and namespace
  and reads the ORC object:
  * Available: returns its ID.
  * Missing, or still reconciling: returns no ID and no error.
  * Failed with a terminal error in ORC: returns a CAPO terminal
    error. The machine conditions then show the failure with the
    `DependencyFailed` reason instead of looking like they're still
    waiting. The controller keeps retrying, as it does today for
    images.

* In `ResolveServerSpec`, the `ServerGroup` dependency stays pending
  while there is no ID. The existing "Waiting for server dependencies
  to be resolved" condition then lists it, and server creation is
  held.

* The OpenStackServer controller indexes servers by
  `spec.serverGroup.serverGroupRef.name` and watches ORC
  `ServerGroup` objects with the `BecameAvailable` predicate, so
  waiting servers are reconciled as soon as the group is ready.

* The manager gets `get`, `list` and `watch` RBAC on
  `servergroups.openstack.k-orc.cloud`.

## Backward Compatibility

This proposal is backward compatible.

Existing `v1beta1` manifests are unaffected because the `v1beta1` API
remains unchanged.

Existing users of `v1beta2` will keep the same behavior as expected as
long as they do not add the new `serverGroupRef` field.

## Validation

The existing `MinProperties`/`MaxProperties` markers on
`ServerGroupParam` already enforce that exactly one of `id`,
`filter` or `serverGroupRef` is set, and `ResourceReference`
requires a non-empty name. Policy and rules are validated by the ORC
API.

Whether the referenced object exists can't be checked at admission
time. That shows up at runtime, as a pending dependency in the
machine conditions.

## Testing

### Unit tests

* The ORC object doesn't exist: no ID, no error.
* The ORC object is Available: returns its ID.
* The ORC object is still reconciling: no ID, no error.
* The ORC object failed with a terminal error: returns a terminal
  error.

### Conversion tests

* The fuzz tests in `api/v1beta1/conversion_fuzz_test.go` already run
  `v1beta2` to `v1beta1` to `v1beta2` round trips. Once the fuzzer
  fills in `serverGroupRef`, they cover the restore logic for
  OpenStackMachine, OpenStackMachineTemplate, OpenStackCluster and
  OpenStackClusterTemplate.
* An explicit test where only `serverGroupRef` is set: the `v1beta1`
  object has no `serverGroup`, and converting back restores the
  reference.

### API validation tests

Extend the existing `ServerGroupParam` context in
`test/e2e/suites/apivalidations/filters_test.go`:

* Setting only `serverGroupRef` is accepted.
* Setting `serverGroupRef` together with `id` or `filter` is
  rejected.
* An empty `serverGroupRef.name` is rejected.

### E2E tests

Follow what is done for images:

* Create an ORC `ServerGroup` with `soft-anti-affinity` and the move
  label in a kustomize component, next to the ORC images, and patch
  the control plane template to reference it. A soft policy keeps the
  test independent of how many hypervisors the CI devstack has.
* Delete the ORC server groups at the end of the suite, like
  `DeleteAllORCImages` does for images.
* On top of what images do, check through the Nova API that the
  control plane servers are members of the group.

## Documentation

Add a "Server groups" section to
`docs/book/src/clusteropenstack/configuration.md` covering:

* The three ways to pick a server group (`id`, `filter`,
  `serverGroupRef`), and that only one can be set.
* An example with an ORC `ServerGroup` and an
  OpenStackMachineTemplate referencing it.
* The ORC object has to be in the same namespace as the machines, and
  its `cloudCredentialsRef` has to point to the same project as the
  cluster's `identityRef`.
* Machines wait until the ORC object is Available, and how to spot
  that in the conditions.
* Moving machines to another server group, or changing the policy,
  means a new template and a rollout.
* How to pick a policy. Hard `anti-affinity` needs enough hosts for
  the replicas plus any surge during rollouts, so `soft-anti-affinity`
  or `maxServerPerHost` are safer on small clouds.
* `managedOptions.onDelete`. ORC defaults to `delete`, which removes
  the server group from OpenStack when the ORC object is deleted.

In the ORC section of the same page:

* State the minimum ORC version. `ServerGroup` was added in ORC
  v2.2.0, and CAPO watches it whether or not `serverGroupRef` is used,
  so the manager won't start against an older ORC.
* Bump the pinned `ORC_VERSION` in the install instructions, which
  still says v2.0.3.
* Add `servergroups.openstack.k-orc.cloud` to the CRDs that need the
  `clusterctl.cluster.x-k8s.io/move` label.

## Risks and Mitigations

**Hard anti-affinity can block rollouts.** A rollout with surge needs
one more host than the number of replicas. With `anti-affinity`,
Nova's `ServerGroupAntiAffinityFilter` rejects any host that already
has a member (or `maxServerPerHost` members). If no host is left, the
server goes to `ERROR` with "No valid host was found" and the
rollout stalls. The soft policies only weigh hosts, so they never
fail scheduling for this reason.

Mitigation: document the host requirement and recommend
`soft-anti-affinity` or `maxServerPerHost` where hosts are limited.

**The ORC object is deleted while the cluster still uses it.** New
machines wait for an object that won't come back. With the default
`onDelete: delete`, ORC also deletes the server group in OpenStack.
Nova allows this even when the group has members: existing servers
keep running, but they are no longer in any group. Servers that
already resolved the ID but weren't created yet fail, because Nova
can't find the group.

Mitigation: document `onDelete: detach`, and deleting the server
group only after the cluster is gone. ORC itself doesn't block this
case: its `Server` controller has no deletion guard on `ServerGroup`.

**Credentials point to another project.** Server groups belong to a
project, and Nova only finds groups from the caller's own project
unless the caller is admin. If the ORC object was created with
credentials for a different project, server creation fails with a
400 saying the group could not be found.

Mitigation: document the requirement. The error is reported on the
machine conditions.

**ORC is missing or too old.** The reference never resolves and
machines stay pending.

Mitigation: the feature is opt-in, the pending dependency is visible
in the conditions, and the docs state the minimum ORC version.

**`clusterctl move` leaves the server group behind.** After the move,
new machines can't resolve the reference.

Mitigation: document the move label for the CRD and the objects, as
already done for ORC images.

## Alternatives

### Explicitly specify policies and rules directly in the CAPO API

Instead of specifying an ORC object, we could specify the desired
state in the OpenStackMachine spec, then pass it to the ORC
controller. That way, we do not need to create the ServerGroup ahead
of time using ORC, but handle that within the CAPO controller.

```yaml
apiVersion: infrastructure.cluster.x-k8s.io/v1beta2
kind: OpenStackMachineTemplate
metadata:
  name: foo-control-plane
spec:
  template:
    spec:
      flavor:
        filter:
          name: m1.medium
      image:
        filter:
          name: cirros
      serverGroup:
        params:
          policy: anti-affinity
          rules:
            maxServerPerHost: 2
```

### Define ServerGroups in the cluster level instead of per MachineDeployment

Instead of defining server group to a set of machines via
MachineDeployment, we could specify it at the cluster level, which
tells to subsequent resources which policy they should use.

This is not too flexible as it is possible to have as many
MachineDeployment and the user wants, with different configurations
and topologies.

```yaml
apiVersion: infrastructure.cluster.x-k8s.io/v1beta2
kind: OpenStackCluster
metadata:
  name: foo-cluster
spec:
  serverGroups:
    controlPlane: cp-server-group
    workers: workers-server-group
  apiServer:
    managedLoadBalancer:
      enabled: true
  ...
```
