# QEMU Debian 13 builds — boots from existing debian/trixie64 base box (disk_image=true)
# No installer, no preseed. The base box already has vagrant/vagrant credentials.
source "qemu" "debian-13" {
  disk_image   = true
  iso_url      = var.disk_image_url
  iso_checksum = var.disk_image_checksum

  communicator           = "ssh"
  ssh_username           = "vagrant"
  ssh_private_key_file   = "provisioners/keys/vagrant_insecure_key"
  ssh_timeout            = "10m"

  cpus      = 4
  memory    = 4096
  disk_size = 102400

  accelerator  = "kvm"
  machine_type = "q35"

  disk_interface = "virtio"
  net_device     = "virtio-net"

  headless         = true
  output_directory = "${var.output_dir}/tmp"
  vm_name          = "debian-13.qcow2"

  shutdown_command = "echo 'vagrant' | sudo -S shutdown -P now"

  format = "qcow2"
}
