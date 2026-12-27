# gVisor

Builds on: [step 8](usage.md).
New here: a second kernel around the agent container.

The step is one switch in the `Agent` of [step 1](install.md), shown below. Then go through the
[hardening checklist](hardening.md).

From a test cluster with invented objects, the answer of a session that was asked which kernel it runs on:

![The kernel release inside a session is that of gVisor](images/gvisor.svg)

```text
$ curl -fsS -H "Authorization: Bearer $token" "$api/events?namespace=sessions&follow=false&session=kernel-7xtxrxpfve" |
  grep "\"turn.completed\"" | sed "s/^data: //" | jq -r .text
uname -r inside the session: 4.19.0-gvisor
```

One switch runs the agent container, so the wrapper, Claude and all their commands, inside
[gVisor](https://gvisor.dev): a second, small kernel between them and the kernel of the node.
Nothing is installed on the nodes.
It is off by default. To start, gVisor needs a looser seccomp and AppArmor profile on that
container, see [What it needs](#what-it-needs). [examples/gvisor.yaml](../examples/gvisor.yaml) has one Agent.

```yaml
kind: Agent
spec:
  gVisor:
    enabled: true        # default false
    # image: ...         # another gVisor version; default: the operator's
```

- The default image is the chart's `controller.gvisorImage`.
- A changed value applies when the next pod of a session starts.
- `gVisor.enabled` together with `runtimeClassName` or `securityContext.supplementalGroups` is
  refused.
- `gVisor.image` is trusted code: its launcher runs outside the sandbox, in the agent container
  without seccomp and AppArmor.
- Only the agent container runs in gVisor. The proxy and your own init containers and sidecars
  stay ordinary containers beside it. The files and processes of the proxy, with the
  credentials, are not visible from inside.
- The memory limit of each container counts as before.
- gVisor uses the pod's own network (host mode): loopback and the Cilium policy work as before.
  Network calls use the pod's Linux network code instead of gVisor's own, so the isolation is
  somewhat weaker there.
- The agent container starts `/usr/bin/tini -- /usr/local/bin/wrapper`. The entrypoint of an own
  harness image is not used. No volume may be mounted at or below `/aaso`.
- `/tmp` of the harness image has to be a real folder, not a link.

gVisor makes it much harder to break out of the pod. It does not stop an agent from spending the
credential through the allowed host, or from sending data out through allowed hosts.

## What it needs

Image volumes: Kubernetes 1.35 or newer, and containerd 2.1 or newer. And:

| Applies to | What | Why | What it means |
|---|---|---|---|
| the agent container | seccomp `Unconfined` | gVisor sets up its own namespaces and mounts; without it: exit code 128 | someone who breaks out of gVisor finds more of the kernel open than in a session without gVisor |
| the agent container | AppArmor `Unconfined`, on nodes that use AppArmor | the default profile forbids mounts | the same, for file rules |
| the agent container | group = the pod's `fsGroup` | only one group exists inside; otherwise volumes cannot be written | nothing new |
| the pod | no rights; one image volume and one small volume in memory | gVisor's files and state | nothing |
| the namespace | must not enforce the Pod Security levels `baseline` or `restricted` | they refuse `Unconfined` | such namespaces cannot run gVisor sessions; levels that only warn or audit are fine |
| the node | Linux 5.9 or newer, x86_64 or ARM64, user namespaces for ordinary users: `user.max_user_namespaces` above 0, `kernel.unprivileged_userns_clone` 1 where it exists, `kernel.apparmor_restrict_unprivileged_userns` 0 on Ubuntu | gVisor's own needs | checked by nobody in advance; a failure shows in the Session |

The operator sets the first three, also over `harness.securityContext`. What stays as it is:
non-root, no capabilities, no privilege escalation, not privileged, no device, nothing of the
node mounted.

A registry mirror that rewrites the images of containers leaves image volumes alone: name the
mirror in `controller.gvisorImage.repository`. The pod's pull secrets are used.

## When it cannot start

There is no check in advance and no silent fallback. The container ends with exit code 128, and
the Session's message shows gVisor's own line with a hint, for example that seccomp or user
namespaces are blocked. The usual rule for runs that fail to start applies. An image that cannot
be pulled shows in the message while the Session starts.

A volume whose root folder or single file the agent's user cannot open stops the start. Without
gVisor only the access fails. This is likely with NFS, where `fsGroup` is not applied.

## What differs inside

`kubectl exec` and exec probes land beside the sandbox, not in it. A command goes into it with:

```sh
kubectl exec POD -c agent -- /aaso/gvisor/runsc --root=/aaso/run exec agent COMMAND
```

Volumes: RBD, CephFS, NFS, local-path, `emptyDir`, `subPath`, and read-only ConfigMap and Secret
work, with git, sqlite and continuing in a new pod. `hostPath` works only through a
PersistentVolume, since `volumes` refuses it. Four things differ from an ordinary container:

- File locks do not reach out of the sandbox. Between processes of one session they work. Between
  two sessions, or a session and an ordinary pod, that share a CephFS or NFS volume, neither sees
  the lock of the other. No gVisor flag changes that. So no database and no cache that relies on
  file locks may be shared by several gVisor sessions. The same is expected, not measured,
  between Claude and an own sidecar on a shared volume.
- inotify does not report changes made from outside. Looking again does show them.
- Unix sockets and named pipes made inside do not appear on the volume, so an own sidecar cannot
  be reached that way. Use a loopback port.
- Only one group exists inside; files of other groups and users show as nobody.

It is slower. Measured on a cluster: starting many processes about 2 to 3 times, many small
files 2 to 4 times, a sync after thousands of new files on RBD about 10 times. In a local test
with volumes in RAM up to 13 times, `git add` up to 100. Plain computing is about the same. A
session takes about 30 MiB more memory.

The memory limit is not in `/sys/fs/cgroup` inside, so programs that read it there do not find it.
