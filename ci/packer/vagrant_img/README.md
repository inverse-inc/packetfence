# Vagrant box builds

Packer builds the prebuilt Vagrant boxes used by the CI tests, distributed via
the private Linode bucket `packetfence-vagrant-box` (see `upload-to-linode.sh`).
Each build resolves its version at consume time from the box's `metadata.json`
(single source); `t/venom/test-wrapper.sh:prefetch_private_box` pulls the box
with authenticated rclone before `vagrant up`.

| Box | Base | Bakes | Build (`make`) |
|-----|------|-------|----------------|
| `pfdeb13{dev,stable,branch}` | trixie | PacketFence server | `pfdeb13dev` / `…_generic` |
| `pfad13dev` | trixie | Samba4 AD | `pfad13dev` / `pfad13dev_generic` |
| `pfnode13dev` | trixie | node + wireless client tools | `pfnode13dev` / `pfnode13dev_generic` |

## PacketFence maintenance boxes

Maintenance CI jobs build dependencies only, like devel. They set
`VAGRANT_BUILD_TARGET` to `pfdebian13_dependencies` while retaining the
`pfdeb13stable` output name. Release-tag jobs
still use the stable Make targets, which install PacketFence in the box.

After publishing a new maintenance box, update the corresponding `box_version`
pins in `addons/vagrant/inventory/hosts` before running tests. Existing boxes
are unaffected. Maintenance and release-tag builds share the stable namespace,
so keep maintenance tests pinned to the intended dependency-only versions.

## Supporting test VMs

The CI inventory boots `node01`, `node02`, `node03`, `wireless01`, `linux01`,
`linux02` and `ad` from the pinned public `debian/trixie64` box. Vagrant runs
the relevant provisioning plays on the new VM. Nodes install their tools
before switching to the test network, and the AD play provisions Samba with
the VM's management IP.

The optional `pfad13dev` and `pfnode13dev` builds use the same Trixie base.
The node box bakes the serial console, Venom and the client tools via
`nodes_pre_prov.yml`. This build disables the pipeline PPA and leaves
`packetfence-test` to runtime provisioning.

To publish these boxes from a KVM runner with the `vagrant-build` image and
Linode credentials configured, run from the repository root:

```sh
UPLOAD_BOX=yes make -C ci/packer/vagrant_img pfad13dev pfnode13dev
```

Set `USE_PREBUILT_TEST_BOXES=yes` in the test pipeline to use the published
boxes. The runner prefetches them with its existing bucket credentials.
If prefetch fails, Vagrant uses the public Trixie box and provisions the VM.
