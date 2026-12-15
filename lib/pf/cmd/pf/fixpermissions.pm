package pf::cmd::pf::fixpermissions;
=head1 NAME

pf::cmd::pf::fixpermissions add documentation

=head1 SYNOPSIS

 pfcmd fixpermissions <command>

 Commands :
  all                             | executes a fix on the permissions on all PF files
  strict                          | fixes permissions and fails if an existing path cannot be repaired
  file file1 [file2, file3, ...]  | executes a fix on the permissions on a list of files (absolute paths)
    (File(s) must exist and located in /usr/local/pf or /usr/local/fingerbank,
    not in /usr/local/pf/conf/plugins.d: the plugin folders stay root's)

=head1 DESCRIPTION

pf::cmd::pf::fixpermissions

=cut

use strict;
use warnings;

use base qw(pf::base::cmd::action_cmd);

use pf::file_paths qw(
    $bin_dir
    $var_dir
    @log_files
    @stored_config_files
    $install_dir
    $tt_compile_cache_dir
    $generated_conf_dir
    $pfconfig_cache_dir
    $log_dir
    $conf_dir
    $html_dir
    $lib_dir
    $config_version_file
    @secret_config_files
    @private_key_files
    $ui_plugins_conf_dir
);
# the plugin folders, left to root (see _is_plugin_file)
use pf::file_paths qw($ui_plugins_conf_dir);
use pf::log;
use pf::constants::exit_code qw($EXIT_SUCCESS $EXIT_FAILURE);
use pf::constants qw($DIR_MODE $PFCMD_MODE $FILE_MODE $CONF_FILE_MODE $SECRET_FILE_MODE);
use pf::constants::user;
use pf::util;
use File::Find;
use Cwd qw(abs_path);
use Errno qw(ENOENT);

use fingerbank::FilePath;
use fingerbank::Util;

use File::Spec::Functions qw(catfile);

sub default_action { 'all' }

our $STRICT = 0;

sub action_strict {
    my ($self) = @_;
    local $STRICT = 1;
    my $ok = eval { $self->action_all(); 1 };
    unless ($ok) {
        print STDERR "Permission repair failed: $@";
        return $EXIT_FAILURE;
    }
    return $EXIT_SUCCESS;
}

# Some configuration files and generated directories are optional. Skip only
# absent paths; inaccessible paths and dangling symlinks must still fail.
sub _apply_strict {
    my ($operation, $apply, @paths) = @_;
    foreach my $path (@paths) {
        unless (lstat($path)) {
            next if $! == ENOENT;
            die "Cannot inspect $path: $!\n";
        }
        $apply->($path) == 1 or die "Cannot $operation $path: $!\n";
    }
}

# Best-effort outside strict mode; strict mode must not report success.
sub _chmod_failed {
    my ($file) = @_;
    if ($STRICT) {
        return if $! == ENOENT; # removed during the walk: nothing to repair
        die "Cannot chmod $file: $!\n";
    }
    warn qq(Couldn't change the mode of "$file"\n);
}

# File::Find warnings fail strict mode, except for a path removed during the walk.
my $ENOENT_MESSAGE = do { local $! = ENOENT; "$!" };
sub _strict_find_warning {
    my ($message) = @_;
    # warnings::warnif can clear errno before invoking this handler.
    return if $message =~ /: \Q$ENOENT_MESSAGE\E\n(?: at [^\n]*\n)?\z/;
    die $message;
}

sub _chmod {
    my ($mode, @paths) = @_;
    if ($STRICT) {
        _apply_strict('chmod', sub { chmod($mode, $_[0]) }, @paths);
    } else {
        chmod($mode, @paths);
    }
}

=head2 action_all

Fix the permissions on pf and fingerbank files

=cut

sub action_all {
    my $pfcmd = "${bin_dir}/pfcmd";
    my @extra_var_dirs = map { catfile($var_dir,$_) } qw(run cache conf sessions redis_cache redis_queue);
    _changeFilesToOwner(
        'pf',
        @stored_config_files,
        $install_dir,
        $bin_dir,
        $conf_dir,
        $var_dir,
        $lib_dir,
        $generated_conf_dir,
        $tt_compile_cache_dir,
        $pfconfig_cache_dir,
        @extra_var_dirs,
        $config_version_file,
    );
    _changePathToOwnerRecursive('pf', $html_dir);
    _changeFilesToOwner(
        'root',
        $pfcmd,
    );
    _chmod($PFCMD_MODE, $pfcmd);
    _restrictPrivateKeyFiles();
    _removeOthersPermissions($conf_dir);
    _chmod($CONF_FILE_MODE, @stored_config_files, $config_version_file);
    my @secret_files = grep { -f $_ } @secret_config_files;
    _changeFilesToOwner('pf', @secret_files);
    _chmod($SECRET_FILE_MODE, @secret_files);
    _chmod($DIR_MODE, $conf_dir, $var_dir, "$var_dir/redis_cache", "$var_dir/redis_queue");
    _fingerbank();
    print "Fixed permissions.\n";
    return $EXIT_SUCCESS;
}

sub parse_file {
    my ($self,@args) = @_;
    foreach my $file (@args){
        unless(-f $file){
            print STDERR "File $file doesn't exist \n";
            return 0;
        }
        unless($file =~ /\/usr\/local\/pf\// || $file =~ /\/usr\/local\/fingerbank\//){
            print STDERR "File $file is not in an allowed directory \n";
            return 0;
        }
        if (_is_plugin_file($file)) {
            print STDERR "File $file is in $ui_plugins_conf_dir: the plugin folders stay root's \n";
            return 0;
        }
    }
    return 1;
}

=head2 _is_plugin_file

Is the file in the directory of the plugin folders (conf/plugins.d), at any
depth (conf/plugins.d/<name>/plugin.conf, conf/plugins.d/<name>/db/install.sql)?
They are installed by the package manager and trusted as root's
(go/uiplugins/bundle.go): fixpermissions must not give them to pf. The paths
are canonicalized, so another spelling (//, ..) or a symlink pointing into the
directory is caught too (chown follows symlinks).

=cut

sub _is_plugin_file {
    my ($file) = @_;
    my $dir = abs_path($ui_plugins_conf_dir) // $ui_plugins_conf_dir;
    my $path = abs_path($file) // $file;
    return $path eq $dir || index($path, "$dir/") == 0;
}

=head2 action_file

Apply the permission fix on specific(s) file(s)
Will determine the user to set rights to depending on the destination directory
Doesn't work outside /usr/local/pf and /usr/local/fingerbank

=cut

sub action_file {
    my ($self) = @_;
    my (@files) = $self->action_args;

    unless(@files){
        print STDERR "No files specified \n";
        return $EXIT_FAILURE;
    }

    foreach my $file (@files){
        $file = untaint_chain($file);

        my $user;
        if($file =~ /\/usr\/local\/pf\//){
            $user = 'pf';
        }
        elsif($file =~ /\/usr\/local\/fingerbank\//){
            $user = 'fingerbank';
        }
        else {
            print STDERR "Cannot compute user from directory \n";
            return $EXIT_FAILURE;
        }
        _changeFilesToOwner($user,$file);
        chmod(_file_mode($file), $file);
        print "Fixed permissions on file $file \n";
    }

    return $EXIT_SUCCESS;
}

=head2 _file_mode

The mode to apply to a single file: files in the configuration directory, the
configuration version file and fingerbank.conf (it contains the Fingerbank API key)
are not readable by others, and secret files are only readable by the pf group.
The path is canonicalized first, so that a path like /usr/local/pf//conf/pf.conf
gets the same mode as /usr/local/pf/conf/pf.conf

=cut

sub _file_mode {
    my ($file) = @_;
    my $path = _canonical_path($file);
    return $SECRET_FILE_MODE if grep { $path eq _canonical_path($_) } @secret_config_files, @private_key_files;
    return $CONF_FILE_MODE if grep { $path eq _canonical_path($_) } ($config_version_file, $fingerbank::FilePath::CONF_FILE);
    return $CONF_FILE_MODE if index($path, _canonical_path($conf_dir) . "/") == 0;
    return $FILE_MODE;
}

sub _canonical_path {
    my ($path) = @_;
    return abs_path($path) // $path;
}

=head2 _restrictPrivateKeyFiles

The files that hold the private key of the HTTPS certificate (server.key,
server.pem) belong to pf and are not readable by others: the install scripts
used to create server.pem as root:root 0644, which the owner check of
_removeOthersPermissions skips. The mode is limited to $SECRET_FILE_MODE, never
widened: a 0644 server.pem becomes 0640, a 0600 server.key stays 0600.

=cut

sub _restrictPrivateKeyFiles {
    my @files = grep { -f $_ && !-l $_ } @private_key_files;
    return unless @files;
    _changeFilesToOwner('pf', @files);
    for my $file (@files) {
        my $mode = (stat($file))[2];
        chmod($mode & $SECRET_FILE_MODE, untaint_chain($file))
            or _chmod_failed($file);
    }
}

=head2 _removeOthersPermissions

Remove the permissions of others on the regular files under the given directories,
as the Debian package does on the files in the configuration directory.
Only the files owned by the pf user or the pf group are changed, so that pf can still read them.
The plugins directory (conf/plugins.d) is left out with everything below it
(the folder of each plugin, its db directory): it stays root's, as the package
scripts leave it.

=cut

sub _removeOthersPermissions {
    my (@paths) = @_;
    my ($pf_uid, $pf_gid) = ($pf::constants::user::PF_UID, $pf::constants::user::PF_GID);
    return unless defined $pf_uid && defined $pf_gid;
    my $plugins_dir = _canonical_path($ui_plugins_conf_dir);
    local $SIG{__WARN__} = \&_strict_find_warning if $STRICT;
    find({no_chdir => 1, untaint => 1, wanted => sub {
        # $File::Find::name comes from readdir, so it is tainted under -T
        # (pfcmd), and so is everything lstat returns for it: the path is
        # untainted before the lstat, or chmod dies on the tainted mode.
        my $file = untaint_chain($File::Find::name);
        unless (defined $file) {
            die "Cannot untaint $File::Find::name\n" if $STRICT;
            return;
        }
        if (-d $file && _canonical_path($file) eq $plugins_dir) {
            $File::Find::prune = 1;
            return;
        }
        return if -l $file;
        my ($mode, $uid, $gid) = (lstat($file))[2, 4, 5];
        unless (defined $mode) {
            die "Cannot inspect $file: $!\n" if $STRICT && $! != ENOENT;
            return;
        }
        return unless -f _;
        return unless $mode & 07;
        return unless $uid == $pf_uid || $gid == $pf_gid;
        chmod($mode & 07770, $file)
            or _chmod_failed($file);
    }}, @paths);
}

sub _changeFilesToOwner {
    my ($user, @files) = @_;
    my ($uid, $gid);
    if ($user eq 'pf') {
        $uid = $pf::constants::user::PF_UID;
        $gid = $pf::constants::user::PF_GID;
    } else {
        (my $login, my $pass, $uid, $gid) = getpwnam($user);
    }

    if(defined $uid && defined $gid) {
        my ($group, undef, undef, undef)= getgrgid($gid);
        if ($STRICT) {
            _apply_strict('chown', sub { chown($uid, $gid, $_[0]) }, @files);
        } else {
            chown $uid, $gid, @files;
        }
    }
    else {
        my $msg = "Problem getting group and user id for $user\n";
        die $msg if $STRICT;
        print STDERR $msg;
        get_logger->error($msg);
    }
}

sub _changePathToOwnerRecursive {
    my ($user,@paths) = @_;
    my ($login,$pass,$uid,$gid) = getpwnam($user);
    if(defined $uid && defined $gid) {
        my ($group, undef, undef, undef)= getgrgid($gid);
        # File::Find warns and skips directories it cannot traverse.
        local $SIG{__WARN__} = \&_strict_find_warning if $STRICT;
        finddepth ({no_chdir=>1, untaint=>1, wanted=>sub {
            if( ! -l $File::Find::name) {
                my $file = untaint_chain($File::Find::name);
                die "Cannot untaint $File::Find::name\n" if $STRICT && !defined $file;
                unless (chown($uid, $gid, $file)) {
                    return if $STRICT && $! == ENOENT;
                    my $message = "Cannot chown $File::Find::name: $!\n";
                    die $message if $STRICT;
                    warn $message;
                }
            }
        }}, @paths);
    }
    else {
        my $msg = "Problem getting group and user id for $user\n";
        die $msg if $STRICT;
        print STDERR $msg;
        get_logger->error($msg);
    }
}


sub _fingerbank {
    fingerbank::Util::fix_permissions();
    return unless $STRICT;

    # Older Fingerbank helpers ignore failed chown/chmod calls. Check their
    # postconditions without requiring a new Fingerbank package for this upgrade.
    my (undef, undef, $uid, $gid) = getpwnam($fingerbank::Constant::FINGERBANK_USER);
    defined($uid) && defined($gid) or die "Cannot look up the Fingerbank account\n";
    # Newer Fingerbank releases make fingerbank.conf 0660 (API key), older ones 0664.
    my %modes = (
        (map { $_ => [$fingerbank::Constant::FILE_PERMISSIONS] } @fingerbank::FilePath::FILES),
        (map { $_ => [$fingerbank::Constant::PATH_PERMISSIONS] } @fingerbank::FilePath::PATHS),
        $fingerbank::FilePath::CONF_FILE => [0660, $fingerbank::Constant::FILE_PERMISSIONS],
    );
    my %required = map { $_ => 1 } @fingerbank::FilePath::PATHS;
    foreach my $path (sort keys %modes) {
        unless (lstat($path)) {
            next if $! == ENOENT && !$required{$path};
            die "Cannot inspect $path: $!\n";
        }
        my @stat = stat($path);
        @stat or die "Cannot stat $path: $!\n";
        if ($stat[4] != $uid || $stat[5] != $gid || !grep { ($stat[2] & 07777) == $_ } @{$modes{$path}}) {
            die sprintf("Incorrect permissions on %s: got %s:%s %04o, expected %s:%s %04o\n",
                $path, $stat[4], $stat[5], $stat[2] & 07777, $uid, $gid, $modes{$path}[0]);
        }
    }
}

=head1 AUTHOR

Inverse inc. <info@inverse.ca>

Minor parts of this file may have been contributed. See CREDITS.

=head1 COPYRIGHT

Copyright (C) 2005-2026 Inverse inc.

=head1 LICENSE

This program is free software; you can redistribute it and::or
modify it under the terms of the GNU General Public License
as published by the Free Software Foundation; either version 2
of the License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program; if not, write to the Free Software
Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA  02110-1301,
USA.

=cut

1;

