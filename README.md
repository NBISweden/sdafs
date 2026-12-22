# sdafs

This repository provides a FUSE file system driver for the sensitive data
archive. The intended use is to provide an easy way to use the archive
off-platform.

## About

sdafs allows for attaching to ("mounting") an SDA Download server so that the
datasets you have access to appear as local files.

## Supported platforms

### Windows

sdafs is supported for use under Windows, but has some caveats:

- use of [winfsp](https://winfsp.dev/) is required, it needs to be installed for
  sdafs to work (the "Core" component is enough)
- only 64-bit Windows (amd64 and arm64) is supported
- the mount point must be a drive letter (e.g. `X:`) or a directory that does
  not exist yet
- sdafs doesn't currently have built-in unmounting or detaching on Windows, to
  unmount the file system, terminate sdafs (e.g. by pressing Ctrl-C in the
  terminal where it's running)

When downloading, pick `x86_64` for most PCs (Intel or AMD), or `arm64` for
ARM-based PCs (e.g. Snapdragon), as shown under Settings -> System -> About.

### macOS

On macOS 26 and later, sdafs is supported for use with
[macFUSE](https://macfuse.github.io/) and its FSKit components (the kernel
extension requiring reduced security level is _NOT_ necessary).

For special information about macOS, see
[macOS peculiarities](#macos-peculiarities) below.

When downloading, macOS is identified as Darwin (the Unix-like core system used
by macOS). Pick `arm64` for Apple Silicon (M1 and later) or `x86_64` for
Intel-based Macs.

### Linux (traditional FUSE setup)

This should work as a regular user (without additional privileges) on any
modern system providing the FUSE stack (i.e. `fusermount3`).

## Legacy support

For use with the older download interface for the SDA, there's a legacy version
(version 1) of sdafs that still receives important updates. There is no guarantee
for future maintenance of this version. This version is also not supported on
macOS.

To determine which version you need, you can see whether your download service
offers a `/service-info` (e.g.
[https://download.bp.nbis.se/service-info](https://download.bp.nbis.se/service-info)).
If that works and gives you something about "SDA Download", the service you
want to use likely runs a recent enough version of the download service and you
should pick the mainline version of sdafs.

If you instead get an error (e.g. 404/Not found), they're probably running the
legacy download service and you'll need to use sdafs version 1.

To download the legacy version, pick the most recent v1 release from the GitHub
[Releases](../../releases) page.

## Installation

Just download the corresponding binary for your system from the repository's
[Releases](../../releases) page. The location of the binary at runtime
shouldn't matter (but the current directory may influence how path references
are interpreted, e.g. for pointing to a credentials file).

## Usage

To be usable, you need to have been granted access to datasets, for bigpicture
you can view available datasets and apply for access in
[REMS](https://bp-rems.sd.csc.fi/).

Once you have been granted access, you can download a configuration file with
access credentials from the
[login site](https://login.bp.nbis.se/).

Armed with you configuration (e.g. in `~/Download/s3cmd.conf`), you can launch
`sdafs` at `/where/you/want/to/mount` as so:

```bash
sdafs --credentialsfile ~/Download/s3cmd.conf /where/you/want/to/mount
```

### Tuning

The amount of data asked for in each request can be tuned with `--chunksize`.
What is best for you will depend on your use case - if you read files
sequentially (e.g. as making a copy), a fairly large value is likely to give
better performance (although with diminishing returns). If you instead have
a very random access pattern, a smaller value may be useful (again, with
diminishing returns when reducing).

A good way to think about this is that each request take a certain minimum
amount of time (e.g. because signals mean to travel back and forth,
authentication needs to be check, bookkeeping be done et.c.) and has another
part that depends on the request size (transferring more data takes longer).

If the additionally transferred data isn't used, obviously it's not worth doing
the transfer. But it is likely better (faster) to do one larger transfer than
two (or more) smaller.

### Troubleshooting

By default (except on Windows), `sdafs` will daemonize after some rudimentary
checks. After that, additional messages can be seen in the log file (`sdafs.log`
in the current directory unless overridden when running in the background).
Alternatively, `sdafs` can be run without detaching by passing
`--foreground` (this is the default mode on Windows).

The verbosity of messages can be controlled through `--loglevel`, which takes
a number corresponding to [slog levels](https://pkg.go.dev/log/slog#Level). To
get more than you probably want, use a low number, e.g. `-50` (minus fifty).

#### macOS peculiarities

You probably need to remove sdafs from quarantine before use,
e.g. `xattr -d com.apple.quarantine ./sdafs` should accomplish that from a
terminal where you have unpacked your download.

The system also offers other protections that limit where you may use sdafs. A
number of directories will be unavailable for mounting (at that level and below
them), these currently include `Desktop`, `Documents`, `Downloads` and `Library`
in your home directory.

From testing, just installing macFUSE should be enough, but if you
see issues related to that, you may want to visit System Settings -> General ->
Login Items & Extensions -> Extensions, select "By Category" and press the
information button (i in a circle) for File System Extensions. You should see
`macFUSE` and `macFUSE (local)` and both should be enabled.

### Permissions

By default, `sdafs` will not allow access from other users. For use cases where
that is not enough (e.g. running some tool in a container solution), the flag
`--open` will allow access from all users. This may possibly be needed for use
with e.g. Docker.

Using open may require a more liberal configuration for fuse than some systems
have as default (in particular, it's likely to require `user_allow_other` being
allowed in `/etc/fuse.conf`, which likely require root privileges to change).

## CSI

We also provide a CSI driver to allow usage with kubernetes. Due to its nature,
providing system services this likely needs exceptions/acknowledgements from
security monitoring/admission systems.

There is a helm chart provided for installation, available at
`oci://ghcr.io/nbisweden/charts/sdafs` with the appropriate version tag.
See `charts/sdafs/values.yaml` for possible deployment options

### Running sdafs CSI inside Kubernetes

Due to its nature as a CSI driver it requires a fair bit of permissions that
may require acknowledgements/exceptions from security policies, these are:

- In pod `securityContext`:
  - `runAsUser: 0`
    - needed to access the directory to actually mount directories for pods
- In container `securityContext`:
  - `privileged: true`
    - needed since we need to use bidirectional mount propagate for mounts
      to show up outside of the CSI pod
  - `allowPrivilegeEscalation: true`
    - Required due to `privileged: true` above
- In `volumes`, there are a number of `hostPath` volumes:
  - `/var/lib/kubelet/plugins_registry`
    - needed to register the CSI plugin with the system
  - `/var/lib/kubelet/plugins/csi.sda.nbis.se`
    - Used for communication with attcher and provisioner. Could possibly be
      worked around by putting attacher and provisioner in the same pod,
      but that would mean they effectively run with more privileges and less
      separation from the high privileges needed to mount the pod directories
      whiile we'd still need the other `hostPath` volumes
  - `/var/lib/kubelet/pods`
    - `kubelet` will make directories for pods under this directory where we
      need to mount sdafs (`kubelet`) binds it into the right place in the
      appropriate container mount namespace. Permissions analogue to
      `root` privilege in the host namespace is required to create/stat these
      directories
  - `/dev/fuse`
    - Needed for integration with the FUSE kernel portions

There is a `Dockerfile` in the repository for building container images with minimal
extra contents and images should be published to the `ghcr.io/nbisweden/sdafs`
repository upon releases.

### Running sdafs CSI outside kubernetes

The sdafs CSI driver can also be run "outside" of kubernetes. It must still
be run with access to the respective host mount namespace (i.e. typically
alongside `kubelet`). Similarly, using a provisioner is still mandatory.

### Credentials provisioning

The csi-provisioner as used will manage secret provisioning when configured in
the `StorageClass`. This allows a flexible way of providing secrets with the
ability to use templates.

The default `StorageClass` will look for a `Secret` in the same namespace as the
`PersistantVolumeClaim` the provisioner is trying to satisfy, as for the actual
name of the `Secret`, the example will pick that up from annotations to the
`PersistantVolumeClaim` (expecting an annotation `sda.nbis.se/token-secret`,
but that is also configurable). Similarly to how the `StorageClass` allows
specifying what `Secret` to pick up the credentials from, it also allows you to
specify what key in the `Secret` to use by
passing a `tokenkey` (defaults to `token`)

The appointed `Secret` will be searched for the key mentioned above. The value
will be used to create the file with credentals information passed to `sdafs`.

Using templates in `StorageClass` allows for very flexible scenarios, e.g.
having multiple `PersistantVolumeClaim`s in a namespace using credentials
provided by different `Secret`s.

### Compatibility and caveats

This setup has been tested in single node scenarios with minikube and multi-node
with RKE2. There are no known reasons things should suddenly break but
testing in multi-node scenarios happens only infrequently.

The current examples also doesn't do any healthchecking due to lack of sensible
probes. If possible, having that would be an
improvement. We haven't seen or investigated
[csi-utils#66](https://github.com/kubernetes-csi/csi-lib-utils/issues/66) so
that could possibly be a reason they'd be _needed_ rather than just a very good
idea.

### NetworkPolicy

The helm chart currently does not provide any `NetworkPolicy`. If you will
provide one yourself, the pods from the csi-sdafs DaemonSet require egress
connectivity to DNS (with appropriate ingress for UDP) and the desired SDA
endpoint. The attacher/provisioner DaemonSet require egress connectivity to DNS,
the kubernetes API service. It offers diagnostic services via http at :4001 and
:4002 but no effort is made to expose them outside of the pods.

## Using the sdafs CSI driver to access an archive as a user in kubernetes

To consume storage as a user, assuming someone has configured sdafs CSI and
created the appropriate `StorageClass` (e.g.as `sdafs`) by deploying with helm,
you can create a persistent volume claim as per:

```text

apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: sdafs-test-pvc
  annotations:
    sda.nbis.se/token-secret: default-token
spec:
  accessModes:
    - ReadOnlyMany
  # the resources here are not used but must be there
  resources:
    requests:
      storage: 1Gi
  storageClassName: sdafs
  volumeMode: Filesystem
```

and then put your token in the secret `default-token` (put your actual token
to the right of token).

```text

apiVersion: v1
kind: Secret
metadata:
  name: default-token
stringData:
  token: eyJraW...
```

After having done so, you should be able to create a pod that gets served
from the archive:

```text
apiVersion: v1
kind: Pod
metadata:
  name: sdafs-test-pod
spec:
  containers:
    - image: ubuntu
      name: atestpod
      command:
        - /bin/sleep
        - "90000"
      resources: {}
      volumeMounts:
        - mountPath: /data
          name: my-sda
  volumes:
    - name: my-sda
      persistentVolumeClaim:
        claimName: sdafs-test-pvc
```

Once you have such a pod, you can see your available datasets under `/data`.

```bash
$ kubectl exec -it sdafs-test-pod -- ls /data
dataset1 dataset2
```
