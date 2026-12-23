
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/thejaykobe/k3os)
![GitHub release (latest SemVer including pre-releases)](https://img.shields.io/github/v/release/thejaykobe/k3os?include_prereleases&label=release&sort=semver)

# NOTES

## Maintenance lifecycle

Each release is tagged on three active branches, one per k3s minor. The actively-maintained set is `v1.35.x`, `v1.36.x`, `v1.37.x`. `v1.34.x` is frozen at `v1.34.12_k3s1-1.0.6-rc1`, and earlier minors (`v1.30.x`, `v1.33.x`) at their final `-1.0.1` tag; nodes still on them see no new upgrades until they move to a maintained channel.

## Per-minor upgrade channels

Every image ships a channel plan for each maintained minor (`k3os-1-35.yaml`, `k3os-1-36.yaml`, `k3os-1-37.yaml`), plus the frozen `k3os-1-34.yaml`, under [overlay/share/rancher/k3s/server/manifests/system-upgrade-plans](https://github.com/thejaykobe/k3os/tree/v1.37.x/overlay/share/rancher/k3s/server/manifests/system-upgrade-plans). The dashed filenames are required: k3s derives an AddOn name by truncating at the first dot, so `k3os-1.NN.yaml` collapsed into a single `k3os-1` AddOn and the plans clobbered each other on reconcile. Dashes keep each plan's AddOn identity unique.

To put a node on a channel, label it:

    kubectl label nodes --all 'k3os.io/upgrade=latest-1.37.x' --overwrite

Because every image carries every channel, a node can move between channels (e.g. `latest-1.35.x` → `latest-1.36.x`) just by changing that label. Each plan's pinned `version` is bumped per release so nodes on a channel auto-upgrade as new patches land on that minor.

## rancher-system-agent (1.0.6+)

Every image at 1.0.6 and later ships `rancher-system-agent` at `/sbin/rancher-system-agent`, enabled by OpenRC in the `default` runlevel. The service is dormant on fresh installs — it only starts if `/etc/rancher/agent/config.yaml` is present (populated by the Rancher-generated node-registration one-liner, or by cloud-config).

### Why it is here

Rancher-imported clusters had a reboot-regression where the Rancher-rotated CA + cluster-registration token in the `cattle-credentials-*` Secret kept getting clobbered. Root cause: Rancher's import manifest ends up in `/var/lib/rancher/k3s/server/manifests/`, and k3s's AddOn controller re-reconciles files there on every start — replaying the OLD Secret and so breaking `cattle-cluster-agent`'s connection back to Rancher Manager. With `rancher-system-agent` present, CA + token rotation flows as push-model Plans from Rancher Manager through the agent's TLS websocket, so there is no file to replay-clobber.

### Registering a node

Run the registration `curl … | sh` snippet that Rancher Manager generates for the cluster. The snippet writes `/etc/rancher/agent/config.yaml` + `/etc/rancher/agent/cattle-id`, starts the service, and from then on OpenRC re-starts it on every boot; the agent reconnects to Rancher automatically. No re-registration is needed after a reboot or an OS upgrade.

If you have affected nodes already stuck on the old flow, the one-time cleanup is: delete the stale Rancher import manifest from `/var/lib/rancher/k3s/server/manifests/` on each node, then let Rancher Manager push a fresh Plan.

## Grype vulnerability scanning (1.0.3+)

Every tag build runs `anchore/scan-action` against the just-pushed multi-arch image and uploads SARIF to the GitHub Security tab (category `grype-image`). The scan reports findings but does not fail the build; cert-rotating / dep-bumping each release keeps the finding count moving in the right direction.


## What's new in 1.0.8

Tags: `v1.35.12_k3s1-1.0.8`, `v1.36.8_k3s1-1.0.8`, `v1.37.4_k3s1-1.0.8` (k3s v1.35.12 / v1.36.8 /
v1.37.4, kernel `5.15.0-217` with the fix for CVE-2026-139281 in netfilter IPv6 reassembly,
Go 1.26.12, refreshed userland tools). The firewall is opt-in; the guest-agent changes and
fixes below take effect on the first boot of 1.0.8.

### Host firewall (opt-in)

`k3os.firewall` closes every port on the node except the Kubernetes API (6443) and the
Traefik ingress (80/443). **SSH is blocked by default** once it is on. Before enabling it on
a node you manage over SSH, add your management network to `trusted_sources` (or set
`allow_ssh: true`), or you will need the console to get back in.

```yaml
k3os:
  firewall:
    enabled: true
    trusted_sources:
    - 192.168.10.0/24   # management network: may reach every port, SSH included
    log_dropped: true   # optional: log dropped packets as "k3os-fw: ..."
```

- New nodes: put the block in `config.yaml` before installing; the rules load at boot,
  before the network and k3s start.
- Running nodes: edit `/var/lib/rancher/k3os/config.yaml` (or add a file under
  `/var/lib/rancher/k3os/config.d/`, which does not exist on a new install until you create
  it), then run `sudo k3os config --firewall`. It reloads only
  the firewall, without restarting k3s, and exits non-zero if the rules could not be applied.
- Open SSH for a maintenance window and close it again:

  ```bash
  sudo mkdir -p /var/lib/rancher/k3os/config.d
  printf 'k3os:\n  firewall:\n    allow_ssh: true\n' | sudo tee /var/lib/rancher/k3os/config.d/90-ssh.yaml
  sudo k3os config --firewall
  # ...work...
  sudo rm /var/lib/rancher/k3os/config.d/90-ssh.yaml && sudo k3os config --firewall
  ```

- Check it: `sudo rc-service k3os-firewall status`, `sudo iptables -t mangle -S K3OS-FIREWALL`,
  and with `log_dropped`, `sudo dmesg | grep k3os-fw:`.
- Multi-node clusters: list every node's address (or their subnet) in `trusted_sources` on
  every node; the single-node profile does not open the inter-node ports.

Full reference: [`k3os.firewall`](#k3osfirewall).

### Guest agents for Xen, Proxmox and VMware

The guest agent for the detected hypervisor is enabled at boot, and no other:

- **XCP-ng / XenServer**: new `xe-guest-utilities`; the host shows the VM's IPs and OS.
- **Proxmox VE** (and other KVM hosts): `qemu-guest-agent` runs only when the VM has the
  agent channel. Enable *VM → Options → QEMU Guest Agent*, then stop and start the VM.
- **VMware**: `open-vm-tools` now runs only on VMware.

See [Hypervisor guest agents](#hypervisor-guest-agents).

### Fixes

- `ccapply`, `issue` and `cloud-config` no longer show as `crashed` in `rc-status` after
  every boot, and `open-vm-tools` no longer shows as `crashed` off VMware, so `rc-status`
  and `rc-service <name> status` reflect real failures.
- `k3os config` no longer rewrites `write_files` entries that have not changed. Rewriting a
  connman service file made connman drop and re-add the node's address on every run.

### Upgrading to 1.0.8

Upgrade as usual through your node's channel (see
[Per-minor upgrade channels](#per-minor-upgrade-channels)); every 1.0.8 image pins all
channel plans to 1.0.8. Upgrading never closes ports by itself: the firewall stays off until
`enabled: true` is set. To check a node after the upgrade:

```bash
grep PRETTY /etc/os-release   # e.g. PRETTY_NAME="k3OS v1.37.4_k3s1-1.0.8"
sudo rc-status boot           # your hypervisor's guest agent, nothing "crashed"
sudo rc-status default
```

# k3OS

k3OS is a Linux distribution designed to remove as much OS maintenance
as possible in a Kubernetes cluster. It is specifically designed to only
have what is needed to run [k3s](https://github.com/rancher/k3s). Additionally
the OS is designed to be managed by `kubectl` once a cluster is bootstrapped.
Nodes only need to join a cluster and then all aspects of the OS can be managed
from Kubernetes. Both k3OS and k3s upgrades are handled by the k3OS operator.

1. [Quick Start](#quick-start)
1. [Design](#design)
1. [Installation](#installation)
1. [Configuration](#configuration)
1. [Upgrade/Maintenance](#upgrade-and-maintenance)
1. [Building](#building)
1. [Configuration Reference](#configuration-reference)

## Quick Start

Download the ISO from the latest [release](https://github.com/thejaykobe/k3os/releases) and run it
in VMware, VirtualBox, KVM, or bhyve. The server will automatically start a single node Kubernetes cluster.
Log in with the user `rancher` and run `kubectl`. This is a "live install" running from the ISO media
and changes will not persist after reboot.

To copy k3OS to local disk, after logging in as `rancher` run `sudo k3os install`. Then remove the ISO
from the virtual machine and reboot.

Live install (boot from ISO) requires at least 2GB of RAM. Local install requires 1GB RAM.

## Design

Core design goals of k3OS are

1. Minimal OS for running Kubernetes by way of k3s
2. Ability to upgrade and configure using `kubectl`
3. Versatile installation to allow easy creation of OS images.

### File System Structure

Critical to the design of k3OS is how that file system is structured. A booted system will
look as follows

```
/etc - ephemeral
/usr - read-only (except /usr/local is writable and persistent)
/k3os - system files
/home - persistent
/var - persistent
/opt - persistent
/usr/local - persistent
```

#### /etc

All configuration in the system is intended to be ephemeral. If you change anything in `/etc` it
will revert on next reboot. If you wish to persist changes to the configuration they must be done
in the k3OS `config.yaml` which will be applied on each boot.

#### /usr

The entire user space is stored in `/usr` and as read-only. The only way to change `/usr` is to
change versions of k3OS. The directory `/usr/local` is a symlink to `/var/local` and therefore
writable.

#### /k3os

The k3OS directory contains the core operating system files references on boot to construct the
file system. It contains squashfs images and binaries for k3OS, k3s, and the Linux kernel. On
boot the appropriate version for all three will be chosen and configured.

#### /var, /usr/local, /home, /opt

Persistent changes should be kept in `/var`, `/usr/local`, `/home`, or `/opt`.

### Upstream Distros

Most of the user-space binaries comes from Alpine and are repackaged for k3OS. Currently the
kernel source is coming from Ubuntu 20.04 LTS. Some code and a lot of inspiration came from
[LinuxKit](https://github.com/linuxkit/linuxkit)

## Installation

### Interactive Installation

Interactive installation is done from booting from the ISO. The installation is done by running
`k3os install`. The `k3os install` sub-command is only available on systems booted live.
An installation to disk will not have `k3os install`. Follow the prompts to install k3OS to disk.

***The installation will format an entire disk. If you have a single hard disk attached to the system
it will not ask which disk but just pick the first and only one.***

### Automated Installation

Installation can be automated by using kernel cmdline parameters. There are a lot of creative
solutions to booting a machine with cmdline args. You can remaster the k3OS ISO, PXE boot,
use qemu/kvm, or automate input with packer. The kernel and initrd are available in the k3OS release
artifacts, along with the ISO.

The cmdline value `k3os.mode=install` or `k3os.fallback_mode=install` is required to enable automated installations.
Below is a reference of all cmdline args used to automate installation

| cmdline                 | Default | Example                                           | Description                     |
|:------------------------|---------|---------------------------------------------------|---------------------------------|
| k3os.mode               |         | install                                           | Boot k3OS to the installer, not an interactive session |
| k3os.fallback_mode      |         | install                                           | If a valid K3OS_STATE partition is not found to boot from, run the installation |
| k3os.install.silent     | false   | true                                              | Ensure no questions will be asked |
| k3os.install.force_efi  | false   | true                                              | Force EFI installation even when EFI is not detected |
| k3os.install.device     |         | /dev/vda                                          | Device to partition and format (/dev/sda, /dev/vda) |
| k3os.install.config_url |         | [https://gist.github.com/.../dweomer.yaml](https://gist.github.com/dweomer/8750d56fb21a3fbc8d888609d6e74296#file-dweomer-yaml) | The URL of the config to be installed at `/k3os/system/config.yaml` |
| k3os.install.iso_url    |         | https://github.com/thejaykobe/k3os/../k3os-amd64.iso | ISO to download and install from if booting from kernel/vmlinuz and not ISO. |
| k3os.install.no_format  |         | true                                              | Do not partition and format, assume layout exists already |
| k3os.install.tty        | auto    | ttyS0                                             | The tty device used for console |
| k3os.install.debug      | false   | true                                              | Run installation with more logging and configure debug for installed system |
| k3os.install.power_off  | false   | true                                              | Shutdown the machine after install instead of rebooting |

#### Custom partition layout

By default k3OS expects one partition to exist labeled `K3OS_STATE`. `K3OS_STATE` is expected to be an ext4 formatted filesystem with at least 2GB of disk space. The installer will create this
partitions and file system automatically, or you can create them manually if you have a need for an advanced file system layout.

### Bootstrapped Installation

You can install k3OS to a block device from any modern Linux distribution. Just download and run [install.sh](https://raw.githubusercontent.com/thejaykobe/k3os/master/install.sh).
This script will run the same installation as the ISO but is a bit more raw and will not prompt for configuration.

```
Usage: ./install.sh [--force-efi] [--debug] [--tty TTY] [--poweroff] [--takeover] [--no-format] [--config https://.../config.yaml] DEVICE ISO_URL

Example: ./install.sh /dev/vda https://github.com/thejaykobe/k3os/releases/download/v0.10.0/k3os.iso

DEVICE must be the disk that will be partitioned (/dev/vda). If you are using --no-format it should be the device of the K3OS_STATE partition (/dev/vda2)

The parameters names refer to the same names used in the cmdline, refer to README.md for
more info.
```

### Remastering ISO

To remaster the ISO all you need to do is copy `/k3os` and `/boot` from the ISO to a new folder. Then modify `/boot/grub/grub.cfg` to add whatever kernel cmdline args for auto-installation.
To build a new ISO just use the utility `grub-mkrescue` as follows:

```bash
# Ubuntu: apt install grub-efi grub-pc-bin mtools xorriso
# CentOS: dnf install grub2-efi grub2-pc mtools xorriso
# Alpine: apk add grub-bios grub-efi mtools xorriso
mount -o loop k3os.iso /mnt
mkdir -p iso/boot/grub
cp -rf /mnt/k3os iso/
cp /mnt/boot/grub/grub.cfg iso/boot/grub/

# Edit iso/boot/grub/grub.cfg

grub-mkrescue -o k3os-new.iso iso/ -- -volid K3OS
```

GRUB2 CAVEAT: Some non-Alpine installations of grub2 will create `${ISO}/boot/grub2` instead of `${ISO}/boot/grub`
which will generally lead to broken installation media. Be mindful of this and modify the above commands
(that work with this path) accordingly. *Systems that exhibit this behavior typically have `grub2-mkrescue`
on the path instead of `grub-mkrescue`.*

### Takeover Installation

A special mode of installation is designed to install to a current running Linux system. This only works on ARM64 and x86_64. Download [install.sh](https://raw.githubusercontent.com/thejaykobe/k3os/master/install.sh)
and run with the `--takeover` flag. This will install k3OS to the current root and override the grub.cfg. After you reboot the system k3OS will then delete all files on the root partition that are not k3OS and then shutdown. This mode is particularly handy when creating cloud images. This way you can use an existing base image like Ubuntu and install k3OS over the top, snapshot, and create a new image.

In order for this to work a couple of assumptions are made. First the root (/) is assumed to be an ext4 partition. Also it is assumed that grub2 is installed and looking for the configuration at `/boot/grub/grub.cfg`. When running `--takeover` ensure that you also set `--no-format` and DEVICE must be set to the partition of `/`. Refer to the AWS packer template to see this mode in action. Below is any example of how to run a takeover installation.

```bash
./install.sh --takeover --debug --tty ttyS0 --config /tmp/config.yaml --no-format /dev/vda1 https://github.com/thejaykobe/k3os/releases/download/v0.10.0/k3os.iso
```

### ARM Overlay Installation

If you have a custom ARMv7 or ARM64 device you can easily use an existing bootable ARM image to create a k3OS setup.
All you must do is boot the ARM system and then extract `k3os-rootfs-arm.tar.gz` to the root (stripping one path,
look at the example below) and then place your cloud-config at `/k3os/system/config.yaml`. For example:

```bash
curl -sfL https://github.com/thejaykobe/k3os/releases/download/v0.10.0/k3os-rootfs-arm.tar.gz | tar zxvf - --strip-components=1 -C /
cp myconfig.yaml /k3os/system/config.yaml
sync
reboot -f
```

This method places k3OS on disk and also overwrites `/sbin/init`.
On next reboot your ARM bootloader and kernel should be loaded,
but then when user space is to be initialized k3OS should take over.
One important consideration at the moment is that k3OS assumes the root device is not read only.
This typically means you need to remove `ro` from the kernel cmdline.
This should be fixed in a future release.

## Configuration

All configuration is done through a single cloud-init style config file that is
either packaged in the image, downloaded though cloud-init or managed by
Kubernetes. The configuration file is found at

```
/k3os/system/config.yaml
/var/lib/rancher/k3os/config.yaml
/var/lib/rancher/k3os/config.d/*
```

The `/k3os/system/config.yaml` file is reserved for the system installation and should not be
modified on a running system. This file is usually populated by during the image build or
installation process and contains important bootstrap information (such as networking or cloud-init
data sources).

The `/var/lib/rancher/k3os/config.yaml` or `config.d/*` files are intended to be used at runtime.
These files can be manipulated manually, through scripting, or managed with the Kubernetes operator.

### Sample `config.yaml`

A full example of the k3OS configuration file is as below.

```yaml
ssh_authorized_keys:
- ssh-rsa AAAAB3NzaC1yc2EAAAADAQAB...
- github:ibuildthecloud
write_files:
- encoding: ""
  content: |-
    #!/bin/bash
    echo hello, local service start
  owner: root
  path: /etc/local.d/example.start
  permissions: '0755'
hostname: myhost
init_cmd:
- "echo hello, init command"
boot_cmd:
- "echo hello, boot command"
run_cmd:
- "echo hello, run command"

k3os:
  data_sources:
  - aws
  - cdrom
  modules:
  - kvm
  - nvme
  sysctl:
    kernel.printk: "4 4 1 7"
    kernel.kptr_restrict: "1"
  dns_nameservers:
  - 8.8.8.8
  - 1.1.1.1
  ntp_servers:
  - 0.us.pool.ntp.org
  - 1.us.pool.ntp.org
  wifi:
  - name: home
    passphrase: mypassword
  - name: nothome
    passphrase: somethingelse
  password: rancher
  server_url: https://someserver:6443
  token: TOKEN_VALUE
  labels:
    region: us-west-1
    somekey: somevalue
  k3s_args:
  - server
  - "--cluster-init"
  environment:
    http_proxy: http://myserver
    https_proxy: http://myserver
  taints:
  - key1=value1:NoSchedule
  - key1=value1:NoExecute
  firewall:
    enabled: true
    allow_ssh: true
    tcp_ports:
    - 8443
    trusted_sources:
    - 192.168.10.0/24
```

Refer to the [configuration reference](#configuration-reference) for full details of each
configuration key.

### Kubernetes

Since k3OS is built on k3s all Kubernetes configuration is done by configuring
k3s. This is primarily done through `environment` and `k3s_args` keys in `config.yaml`.
The `write_files` key can be used to populate the `/var/lib/rancher/k3s/server/manifests`
folder with apps you'd like to deploy on boot.

Refer to [k3s docs](https://github.com/rancher/k3s/blob/master/README.md) for more
information on how to configure Kubernetes.

### Kernel cmdline

All configuration can be passed as kernel cmdline parameters too. The keys are dot
separated. For example `k3os.token=TOKEN`. If the key is a slice, multiple values are set by
repeating the key, for example `k3os.dns_nameserver=1.1.1.1 k3os.dns_nameserver=8.8.8.8`. You
can use the plural or singular form of the name, just ensure you consistently use the same form. For
map values the form `key[key]=value` form is used, for example `k3os.sysctl[kernel.printk]="4 4 1 7"`.
If the value has spaces in it ensure that the value is quoted. Boolean keys expect a value of
`true` or `false` or no value at all means `true`. For example `k3os.install.efi` is the same
as `k3os.install.efi=true`.

### Phases

Configuration is applied in three distinct phases: `initrd`, `boot`, `runtime`. `initrd`
is run during the initrd phase before the root disk has been mounted. `boot` is run after
the root disk is mounted and the file system is setup, but before any services have started.
There is no networking available yet at this point. The final stage `runtime` is executed after
networking has come online. If you are using a configuration from a cloud provider (like AWS
userdata) it will only be run in the `runtime` phase. Below is a table of which config keys
are supported in each phase.

| Key                  | initrd | boot | runtime |
|----------------------|--------|------|---------|
| ssh_authorized_keys  |        |  x   |    x    |
| write_files          |    x   |  x   |    x    |
| hostname             |    x   |  x   |    x    |
| run_cmd              |        |      |    x    |
| boot_cmd             |        |  x   |         |
| init_cmd             |    x   |      |         |
| k3os.data_sources    |        |      |    x    |
| k3os.modules         |    x   |  x   |    x    |
| k3os.sysctls         |    x   |  x   |    x    |
| k3os.ntp_servers     |        |  x   |    x    |
| k3os.dns_nameservers |        |  x   |    x    |
| k3os.wifi            |        |  x   |    x    |
| k3os.password        |    x   |  x   |    x    |
| k3os.server_url      |        |  x   |    x    |
| k3os.token           |        |  x   |    x    |
| k3os.labels          |        |  x   |    x    |
| k3os.k3s_args        |        |  x   |    x    |
| k3os.environment     |    x   |  x   |    x    |
| k3os.taints          |        |  x   |    x    |

### Networking

Networking is powered by `connman`. To configure networking a couple of helper keys are
available: `k3os.dns_nameserver`, `k3os.ntp_servers`, `k3os.wifi`. Refer to the
[reference](#configuration-reference) for a full explanation of those keys. If you wish
to configure a HTTP proxy set the `http_proxy`, and `https_proxy` fields in `k3os.environment`.
All other networking configuration should be done by configuring connman directly by using the
`write_files` key to create connman [service](https://manpages.debian.org/testing/connman/connman-service.config.5.en.html)
files.

### Hypervisor guest agents

At boot `virt-what` detects the hypervisor and only the matching guest agent is enabled;
on bare metal or an unrecognized hypervisor none run.

| Hypervisor | Service | Enabled when |
|---|---|---|
| Proxmox VE, libvirt, OpenStack (KVM/QEMU) | `qemu-guest-agent` | the VM has the guest agent channel. On Proxmox: VM → Options → QEMU Guest Agent → Enabled, then a full stop/start of the VM |
| XCP-ng, XenServer (Xen HVM / PV guests) | `xe-guest-utilities` | always on a Xen guest; never on dom0 |
| VMware ESXi / Workstation / Fusion | `open-vm-tools` | always on VMware |
| Hyper-V | `hv_kvp_daemon`, `hv_vss_daemon`, `hv_fcopy_daemon` | always on Hyper-V |

Check with `rc-status boot`. With the agent running, the hypervisor shows the VM's IP
addresses and OS (Proxmox also uses it for clean shutdown and fs-freeze snapshots).

## Upgrade and Maintenance

Upgrading and reconfiguring k3OS is all handled through the Kubernetes operator. The operator
is still in development. More details to follow. The basic design is that one can set the
desired k3s and k3OS versions, plus their configuration and the operator will roll that out to
the cluster.

### Automatic Upgrades

Integration with [rancher/system-upgrade-controller](https://github.com/rancher/system-upgrade-controller) has been implemented as of [v0.9.0](https://github.com/thejaykobe/k3os/releases/tag/v0.9.0).
To enable a k3OS node to automatically upgrade from the [latest GitHub release](https://github.com/thejaykobe/k3os/releases/latest) you will need to make sure it has the label
`k3os.io/upgrade` with value `latest` (for k3OS versions prior to v0.11.x please use label `plan.upgrade.cattle.io/k3os-latest`). The upgrade controller will then spawn an upgrade job
that will drain most pods, upgrade the k3OS content under `/k3os/system`, and then reboot. The system should come back up running the latest
kernel and k3s version bundled with k3OS and ready to schedule pods.

#### Pre v0.9.0

If your k3OS installation is running a version prior to the v0.9.0 release or one of its release candidates you can setup
the system upgrade controller to upgrade your k3OS by following these steps:

```shell script
# apply the system-upgrade-controller manifest (once per cluster)
kubectl apply -f https://raw.githubusercontent.com/thejaykobe/k3os/v0.10.0/overlay/share/rancher/k3s/server/manifests/system-upgrade-controller.yaml
# after the system-upgrade-controller pod is Ready, apply the plan manifest (once per cluster)
kubectl apply -f https://raw.githubusercontent.com/thejaykobe/k3os/v0.10.0/overlay/share/rancher/k3s/server/manifests/system-upgrade-plans/k3os-latest.yaml
# apply the `plan.upgrade.cattle.io/k3os-latest` label as described above (for every k3OS node), e.g.
kubectl label nodes -l k3os.io/mode plan.upgrade.cattle.io/k3os-latest=enabled # this should work on any cluster with k3OS installations at v0.7.0 or greater
```

### Manual Upgrades

For single-node or development use cases, where the operator is not being used, you can upgrade the rootfs and kernel with the following commands. If you do not specify K3OS_VERSION, it will default to the latest release.

When using an overlay install such as on Raspberry Pi (see [ARM Overlay Installation](#arm-overlay-installation)) the original distro kernel (such as Raspbian) will continue to be used. On these systems the k3os-upgrade-kernel script will exit with a warning and perform no action.

```bash
export K3OS_VERSION=v0.10.0
/usr/share/rancher/k3os/scripts/k3os-upgrade-rootfs
/usr/share/rancher/k3os/scripts/k3os-upgrade-kernel
```

You should always remember to backup your data first, and reboot after upgrading.

#### Manual Upgrade Scripts Have Been DEPRECATED

These scripts have been deprecated as of v0.9.0 are still on the system at `/usr/share/rancher/k3os/scripts`.

## Building

To build k3OS you just need Docker and then run `make`. All artifacts will be put in `./dist/artifacts`.
If you are running on Linux you can run `./scripts/run` to run a VM of k3OS in the terminal. To exit
the instance type `CTRL+a c` to get the qemu console and then `q` for quit.

The source for the kernel is in `https://github.com/thejaykobe/k3os-kernel` and similarly you
just need to have Docker and run `make` to compile the kernel.

## Configuration Reference

Below is a reference of all keys available in the `config.yaml`

### `ssh_authorized_keys`

A list of SSH authorized keys that should be added to the `rancher` user. k3OS primarily
has one user, `rancher`. The `root` account is always disabled, has no password, and is never
assigned a ssh key. SSH keys can be obtained from GitHub user accounts by using the format
`github:${USERNAME}`. This is done by downloading the keys from `https://github.com/${USERNAME}.keys`.

Example

```yaml
ssh_authorized_keys:
- "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC2TBZGjE+J8ag11dzkFT58J3XPONrDVmalCNrKxsfADfyy0eqdZrG8hcAxAR/5zuj90Gin2uBR4Sw6Cn4VHsPZcFpXyQCjK1QDADj+WcuhpXOIOY3AB0LZBly9NI0ll+8lo3QtEaoyRLtrMBhQ6Mooy2M3MTG4JNwU9o3yInuqZWf9PvtW6KxMl+ygg1xZkljhemGZ9k0wSrjqif+8usNbzVlCOVQmZwZA+BZxbdcLNwkg7zWJSXzDIXyqM6iWPGXQDEbWLq3+HR1qKucTCSxjbqoe0FD5xcW7NHIME5XKX84yH92n6yn+rxSsyUfhJWYqJd+i0fKf5UbN6qLrtd/D"
- "github:ibuildthecloud"
```

### `write_files`

A list of files to write to disk on boot. These files can be either plain text, gziped, base64 encoded,
or base64+gzip encoded.

`k3os config` writes them again on every run, except files that are already on disk with the
same content, permissions and owner (1.0.8+). Services that watch their configuration, such as
connman with `/var/lib/connman/*.config`, therefore only react when a file actually changes.

Example

```yaml
write_files:
- encoding: b64
  content: CiMgVGhpcyBmaWxlIGNvbnRyb2xzIHRoZSBzdGF0ZSBvZiBTRUxpbnV4...
  owner: root:root
  path: /etc/connman/main.conf
  permissions: '0644'
- content: |
    # My new /etc/sysconfig/samba file

    SMDBOPTIONS="-D"
  path: /etc/sysconfig/samba
- content: !!binary |
    f0VMRgIBAQAAAAAAAAAAAAIAPgABAAAAwARAAAAAAABAAAAAAAAAAJAVAAAAAA
    AEAAHgAdAAYAAAAFAAAAQAAAAAAAAABAAEAAAAAAAEAAQAAAAAAAwAEAAAAAAA
    AAAAAAAAAwAAAAQAAAAAAgAAAAAAAAACQAAAAAAAAAJAAAAAAAAcAAAAAAAAAB
    ...
  path: /bin/arch
  permissions: '0555'
- content: |
    15 * * * * root ship_logs
  path: /etc/crontab
```

### `hostname`

Set the system hostname. This value will be overwritten by DHCP if DHCP supplies a hostname for
the system.

Example

```yaml
hostname: myhostname
```

### `init_cmd`, `boot_cmd`, `run_cmd`

All three keys are used to run arbitrary commands on startup in the respective phases of `initrd`,
`boot` and `runtime`. Commands are ran after `write_files` so it is possible to write a script to
disk and run it from these commands. That often makes it easier to do longer form setup.

### `k3os.data_sources`

These are the data sources used for download config from cloud provider. The valid options are:

    aws
    cdrom
    digitalocean
    gcp
    hetzner
    openstack
    packet
    scaleway
    vultr

More than one can be supported at a time, for example:

```yaml
k3os:
  data_sources:
  - openstack
  - cdrom
```

When multiple data sources are specified they are probed in order and the first to provide `/run/config/userdata` will halt further processing.

### `k3os.modules`

A list of kernel modules to be loaded on start.

Example

```yaml
k3os:
  modules:
  - kvm
  - nvme
```

### `k3os.sysctls`

Kernel sysctl to setup on start. These are the same configuration you'd typically find in `/etc/sysctl.conf`.
Must be specified as string values.

```yaml
k3os:
  sysctl:
    kernel.printk: 4 4 1 7      # the YAML parser will read as a string
    kernel.kptr_restrict: "1"   # force the YAML parser to read as a string
```

### `k3os.ntp_servers`

**Fallback** ntp servers to use if NTP is not configured elsewhere in connman.

Example

```yaml
k3os:
  ntp_servers:
  - 0.us.pool.ntp.org
  - 1.us.pool.ntp.org
```

### `k3os.dns_nameservers`

**Fallback** DNS name servers to use if DNS is not configured by DHCP or in a connman service config.

Example

```yaml
k3os:
  dns_nameservers:
  - 8.8.8.8
  - 1.1.1.1
```

### `k3os.wifi`

Simple wifi configuration. All that is accepted is `name` and `passphrase`. If you require more
complex configuration then you should use `write_files` to write a connman service config.

Example:

```yaml
k3os:
  wifi:
  - name: home
    passphrase: mypassword
  - name: nothome
    passphrase: somethingelse
```

### `k3os.password`

The password for the `rancher` user. By default there is no password for the `rancher` user.
If you set a password at runtime it will be reset on next boot because `/etc` is ephemeral. The
value of the password can be clear text or an encrypted form. The easiest way to get this encrypted
form is to just change your password on a Linux system and copy the value of the second field from
`/etc/shadow`. You can also encrypt a password using `openssl passwd -1`.

Example

```yaml
k3os:
  password: "$1$tYtghCfK$QHa51MS6MVAcfUKuOzNKt0"
```

Or clear text

```yaml
k3os:
  password: supersecure
```

### `k3os.server_url`

The URL of the k3s server to join as an agent.

Example

```yaml
k3os:
  server_url: https://myserver:6443
```

### `k3os.token`

The cluster secret or node token. If the value matches the format of a node token it will
automatically be assumed to be a node token. Otherwise it is treated as a cluster secret.

Example

```yaml
k3os:
  token: myclustersecret
```

Or a node token

```yaml
k3os:
  token: "K1074ec55daebdf54ef48294b0ddf0ce1c3cb64ee7e3d0b9ec79fbc7baf1f7ddac6::node:77689533d0140c7019416603a05275d4"
```

### `k3os.labels`

Labels to be assigned to this node in Kubernetes on registration. After the node is first registered
in Kubernetes the value of this setting will be ignored.

Example

```yaml
k3os:
  labels:
    region: us-west-1
    somekey: somevalue
```

### `k3os.k3s_args`

Arguments to be passed to the k3s process. The arguments should start with `server` or `agent` to be valid.
`k3s_args` is an exec-style (aka uninterpreted) argument array which means that when specifying a flag with a value one
must either join the flag to the value with an `=` in the same array entry or specify the flag in an entry by itself
immediately followed the value in another entry, e.g.:

```yaml
# K3s flags with values joined with `=` in single entry
k3os:
  k3s_args:
  - server
  - "--cluster-cidr=10.107.0.0/23"
  - "--service-cidr=10.107.1.0/23"

# Effectively invokes k3s as:
# exec "k3s" "server" "--cluster-cidr=10.107.0.0/23" "--service-cidr=10.107.1.0/23" 
```

```yaml
# K3s flags with values in following entry
k3os:
  k3s_args:
  - server
  - "--cluster-cidr"
  - "10.107.0.0/23"
  - "--service-cidr"
  - "10.107.1.0/23"

# Effectively invokes k3s as:
# exec "k3s" "server" "--cluster-cidr" "10.107.0.0/23" "--service-cidr" "10.107.1.0/23" 
```

### `k3os.environment`

Environment variables to be set on k3s and other processes like the boot process.
Primary use of this field is to set the http proxy.

Example

```yaml
k3os:
  environment:
    http_proxy: http://myserver
    https_proxy: http://myserver
```

### `k3os.taints`

Taints to set on the current node when it is first registered. After the
node is first registered the value of this field is ignored.

```yaml
k3os:
  taints:
  - "key1=value1:NoSchedule"
  - "key1=value1:NoExecute"
```

### `k3os.firewall`

An iptables host firewall that closes every port on the node except the ones a
single-node deployment needs. It is **off** unless `enabled` is set. When on, traffic
addressed to the node is dropped unless it is:

- a reply to a connection the node or a pod made (conntrack ESTABLISHED/RELATED),
- from a trusted interface: `lo`, `cni0` and the flannel interfaces (so pods can still
  reach the kubelet, the API server and hostPorts), plus `trusted_interfaces`,
- from one of `trusted_sources`, which may reach every port,
- ICMP echo (unless `disable_ping`), ICMPv6 neighbor discovery and DHCP replies,
- to an open port: the profile's ports, tcp/22 if `allow_ssh`, and `tcp_ports`/`udp_ports`.

**SSH (tcp/22) is blocked by default.** Set `allow_ssh: true` to open it, or list your
management network under `trusted_sources`. Console access is unaffected.

The rules sit in a `K3OS-FIREWALL` chain at the top of the `mangle` table's `PREROUTING`
chain, which runs before kube-proxy and the CNI rewrite addresses. NodePorts and
`LoadBalancer` services published by ServiceLB are therefore closed too, unless their port
is listed. kube-proxy, flannel and network-policy resyncs do not touch the chain. Packets
from outside the node addressed straight into the pod or service network (`--cluster-cidr`
and `--service-cidr` from `k3s_args`, default `10.42.0.0/16` and `10.43.0.0/16`) are
dropped, so the only way in is a published port.

| Key                  | Default       | Description |
|----------------------|---------------|-------------|
| `enabled`            | `false`       | Turn the firewall on. |
| `profile`            | `single-node` | `single-node` opens tcp 6443 (Kubernetes API), 80 and 443 (Traefik ingress). `none` opens nothing but what you list. |
| `allow_ssh`          | `false`       | Open tcp/22. |
| `tcp_ports`          |               | Extra TCP ports; a port (`8443`) or a range (`30000-32767`). |
| `udp_ports`          |               | Extra UDP ports, same format. |
| `trusted_sources`    |               | IPv4/IPv6 addresses or CIDRs allowed to reach every port. |
| `trusted_interfaces` |               | Extra interfaces treated like `lo`; a trailing `+` matches a prefix (`cali+`). Needed for CNIs other than flannel. |
| `disable_ping`       | `false`       | Drop ICMP echo requests. |
| `log_dropped`        | `false`       | Log dropped packets (rate limited) with the prefix `k3os-fw: `. |

The firewall is applied at boot by the `k3os-firewall` OpenRC service, before the network and
k3s start. After editing the config, apply it with:

```bash
sudo k3os config --firewall
```

This regenerates and reloads only the firewall rules, in a single step that never leaves the
node open, and exits non-zero if they could not be applied. Setting `enabled: false` and
running it again removes the rules. A plain `sudo k3os config` also reloads the firewall, but
it applies the rest of the configuration too, **including a k3s restart**; on a single-node
cluster the API and workloads are briefly unavailable.

After each reload the service checks that the kernel holds exactly the rules in
`/etc/k3os/firewall.rules4` and `firewall.rules6`, and loads them again once if not.

**Multi-node clusters**: the `single-node` profile does not open inter-node ports (kubelet
10250, flannel VXLAN 8472/udp, WireGuard 51820-51821/udp, etcd 2379-2380, embedded registry
5001). Put the other nodes' addresses or subnet in `trusted_sources` on every node.

Example

```yaml
k3os:
  firewall:
    enabled: true
    allow_ssh: true
    tcp_ports:
    - 30080
    trusted_sources:
    - 192.168.10.0/24
    log_dropped: true
```

## License

Copyright (c) 2014-2020 [Rancher Labs, Inc.](http://rancher.com)

Licensed under the Apache License, Version 2.0 (the "License"); you may not use
this file except in compliance with the License. You may obtain a copy of the
License at

[http://www.apache.org/licenses/LICENSE-2.0](http://www.apache.org/licenses/LICENSE-2.0)

Unless required by applicable law or agreed to in writing, software distributed
under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
CONDITIONS OF ANY KIND, either express or implied. See the License for the
specific language governing permissions and limitations under the License.
