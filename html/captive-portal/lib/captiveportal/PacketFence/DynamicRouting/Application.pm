package captiveportal::PacketFence::DynamicRouting::Application;

=head1 NAME

captiveportal::DynamicRouting::Application

=head1 DESCRIPTION

Application definition for Dynamic Routing

=cut

use Moose;

use CHI;
use Cache::FileCache;
use Template::AutoFilter;
use pf::constants;
use pf::web::constants;
use pf::log;
use Locale::gettext qw(gettext ngettext);
use captiveportal::Base::I18N;
use pf::node;
use pf::util;
use pf::config::util;
use List::MoreUtils qw(any);
use URI::Escape::XS qw(uri_unescape);
use HTML::Entities;
use pf::constants::web qw($USER_AGENT_CACHE_EXPIRATION);
use pf::web ();
use pf::api::queue;
use pf::file_paths qw($install_dir $captiveportal_profile_templates_path);
use pf::config qw(%Config);
use pf::activation;
use fingerbank::Config;
use captiveportal::DynamicRouting::Module::Root;
use captiveportal::DynamicRouting::Module::RootSSO;
use captiveportal::DynamicRouting::Module::SponsorSSO;
use captiveportal::DynamicRouting::Module::StatusSSO;

has 'session' => (is => 'rw', required => 1);

has 'user_session' => (is => 'rw', required => 1);

has 'root_module' => (is => 'rw', isa => "captiveportal::DynamicRouting::Module::Root|captiveportal::DynamicRouting::Module::RootSSO");

has 'root_module_id' => (is => 'rw');

has 'sub_root_module_id' => (is => 'rw');

# Weak: the request environment holds the stash, which holds the application
has 'request' => (is => 'ro', required => 1, weak_ref => 1);

has 'hashed_params' => (is => 'rw');

has 'profile' => (is => 'rw', required => 1, isa => "pf::Connection::Profile");

has 'template_output' => (is => 'rw');

has 'response_code' => (is => 'rw', isa => 'Int', default => sub{200});

has 'response_headers' => (is => 'rw', default => sub{{}});

has 'title' => (is => 'rw', isa => 'Str|ArrayRef');

# to cache the cache objects
has 'cache_cache' => (is => 'rw', default => sub {{}});

=head2 BUILD

Additionnal building on the application

=cut

sub BUILD {
    my ($self) = @_;
    my $hashed = {};
    my $request = $self->request;
    foreach my $param (keys %{$request->parameters}){
        if($param =~ /^(.+)\[(.+)\]$/){
            $hashed->{$1} //= {};
            $hashed->{$1}->{$2} = $request->parameters->{$param};
        }
        else {
            $hashed->{$param} = $request->parameters->{$param};
        }
    }
    $self->hashed_params($hashed);
};

=head2 lost_devices_cache

The lost devices cache
TODO : migrate this to CHI ?

=cut

sub lost_devices_cache {
    my ($self) = @_;
    $self->cache_cache->{lost_devices_cache} //= new Cache::FileCache( { 'namespace' => 'CaptivePortal_LostDevices' } );
    return $self->cache_cache->{lost_devices_cache};
}

=head2 user_cache

User based cache

=cut

sub user_cache {
    my ($self) = @_;
    return CHI->new(
        driver     => 'SubNamespace',
        chi_object => pf::CHI->new(namespace => 'httpd.portal'),
        namespace  => $self->current_mac,
    );
}

=head2 reached_retry_limit

Test if the retry limit has been reached for a session key
If the max is undef or 0 then check is disabled

=cut

sub reached_retry_limit {
    my ( $self, $retry_key, $max ) = @_;
    return 0 unless $max;
    my $cache = $self->user_cache;
    my $retries = $cache->get($retry_key) || 1;
    $retries++;
    $cache->set($retry_key,$retries,$self->profile->{_block_interval});
    return $retries > $max;
}

=head2 process_fingerbank

Fingerbank processing

=cut

sub process_fingerbank {
    my ( $self ) = @_;

    unless(fingerbank::Config::is_api_key_configured()) {
        get_logger->debug("Skipping Fingerbank processing because no API key is configured");
        return $FALSE;
    }

    # The client IP has no known MAC address (pf::ip4log::ip2mac returns 0)
    unless(valid_mac($self->current_mac)) {
        get_logger->debug("Skipping Fingerbank processing: no valid MAC address for this client");
        return $FALSE;
    }

    my $attributes = pf::fingerbank::endpoint_attributes($self->current_mac);
    if (($attributes->{most_accurate_user_agent} // '') ne $self->current_user_agent) {
        pf::fingerbank::update_collector_endpoint_data($self->current_mac, {
            most_accurate_user_agent => $self->current_user_agent,
            user_agents => {$self->current_user_agent => $TRUE},
        });
    }

    $self->response_headers->{'Accept-CH'} = "ua, platform, arch, model, mobile";
    $self->response_headers->{'Accept-CH-Lifetime'} = "300";

    if(defined($self->request->header("sec-ch-ua"))) {
        my $chua = $self->request->header("sec-ch-ua");
        my $info = {};
        for my $ch (qw(sec-ch-ua-platform sec-ch-ua-model sec-ch-ua-arch)) {
            my $val = $self->request->header($ch);
            if(defined($val)) {
                get_logger->debug("Received client hint header '$ch' => '$val'");
                $info->{$ch} = $val;
            }
        }
        pf::fingerbank::update_collector_endpoint_data($self->current_mac, {
            client_hints => {$chua => $info}, 
        });
    }

    my $client = pf::api::queue->new(queue => 'general');
    $client->notify('fingerbank_process', $self->current_mac);
}

=head2 current_module_id

Get or set the current module ID

=cut

sub current_module_id {
    my ($self, $module_id) = @_;
    if(defined($module_id)){
        get_logger->debug("Setting current module id : $module_id");
        $self->session->{current_module_id} = $module_id;
    }
    else {
        return $self->session->{current_module_id};
    }
}

=head2 current_module

Get the current module as an object

=cut

sub current_module {
    my ($self) = @_;
    return defined($self->current_module_id) ? $captiveportal::PacketFence::DynamicRouting::Factory::INSTANTIATED_MODULES{$self->current_module_id} : undef;
}

=head2 previous_module_id

Get or set the previous module id

=cut

sub previous_module_id {
    my ($self, $module_id) = @_;
    if(defined($module_id)){
        get_logger->debug("Setting previous module id : $module_id");
        $self->session->{previous_module_id} = $module_id;
    }
    else {
        return $self->session->{previous_module_id};
    }
}

sub detect_first_action {
    my ($self) = @_;
    if(defined($self->previous_module_id) && defined($self->current_module_id)
        && $self->previous_module_id ne $self->current_module_id){
        $self->session->{action_made} = $TRUE;
    }
    $self->session->{action_made} //= $FALSE;
    return $self->session->{action_made};
}

=head2 preprocessing

Processing that needs to occur before we execute the application

=cut

sub preprocessing {
    my ($self) = @_;
    my $timer = pf::StatsD::Timer->new({sample_rate => 0.05, level => 6});
    $self->process_destination_url();
    $self->process_fingerbank();
}

=head2 execute

Application execution
This will cycle through the proper modules and the appropriate module will set template_output and status

=cut

sub execute {
    my ($self) = @_;
    my $timer = pf::StatsD::Timer->new({sample_rate => 0.05, level => 6});
    # This will be defined after the first time the user hits the dynamic routing portal
    # Then will be true on the second time he hits the dynamic routing portal
    $self->root_module->execute();
    unless(defined($self->previous_module_id) && $self->previous_module_id eq $self->current_module_id){
        $self->previous_module_id($self->current_module_id);
    }
}

=head2 current_user_agent

The current user agent in the request.
Returns an empty string if it is undefined

=cut

sub current_user_agent {
    my ($self) = @_;
    return $self->request->user_agent ? $self->request->user_agent : "";
}

=head2 current_mac

The MAC address that is tied to the current request

=cut

sub current_mac {
    my ($self) = @_;
    return $self->session()->{"client_mac"};
}

=head2 current_ip

Get the IP address that is tied to the current request

=cut

sub current_ip {
    my ($self) = @_;
    return $self->session()->{"client_ip"};
}

=head2 process_destination_url

Destination URL handling

Will compute it using the following logic :
- Use the Destination URL specified as a param or the one stored in the session
- Check if the profile requires a forced destination URL, in this case use the one of the profile
- If there is no destination URL at this point, use the one from the portal
- Now, if the destination URL points to one of the portal IP or hostname, replace it with the one from the profile

=cut

sub process_destination_url {
    my ($self) = @_;
    my $url = $self->session->{user_destination_url};
    if ( defined($self->session->{portal_module_force_destination_url}) && $self->session->{portal_module_force_destination_url}) {
        $url = $self->session->{destination_url};
    }
    # Return connection profile's redirection URL if destination_url is not set or if redirection URL is forced
    if (!defined($url) || !$url || isenabled($self->profile->forceRedirectURL)) {
        $url = $self->profile->getRedirectURL;
        goto SET_URL;
    }

    my $host;
    my $path;
    eval {
        my $uri = URI::URL->new($url);
        $host = $uri->host();
        $path = $uri->path();
    };
    if($@) {
        get_logger->info("Invalid destination_url $url. Replacing with profile defined one.");
        $url = $self->session->{destination_url} || $self->profile->getRedirectURL;
        goto SET_URL;
    }

    if($path eq $WEB::URL_NETWORK_LOGOFF) {
        get_logger->info("The destination URL is pointing to the network logoff page, will leave it as is.");
        goto SET_URL;
    }

    my @portal_hosts = portal_hosts();
    # if the destination URL points to the portal, we put the default URL of the connection profile
    if ( any { $_ eq $host } @portal_hosts) {
        get_logger->info("Replacing destination URL $url since it points to the captive portal");
        $url = $self->session->{destination_url} || $self->profile->getRedirectURL;
        goto SET_URL;
    }

    # if the destination URL points to a network detection URL, we put the default URL of the connection profile
    if ( any { $_ eq $url } @{$Config{captive_portal}{detection_mecanism_urls}}) {
        get_logger->info("Replacing destination URL $url since it is a network detection URL");
        $url = $self->profile->getRedirectURL;
        goto SET_URL;
    }


SET_URL:
    $url = decode_entities(uri_unescape($url));
    $self->session->{destination_url} = $url;

    get_logger->debug("Destination is : ".$self->session->{destination_url});
}


=head2 render

Render a template inside the application layout

=cut

sub render {
    my ($self, $template, $args) = @_;

    get_logger->debug("Rendering $template");

    my $inner_content = $self->_render($template,$args);
    my $profile = $self->profile;
    $args->{lang} = $self->session->{lang};
    my %saved_fields = %{$self->session->{saved_fields}} if (defined ($self->session->{saved_fields}) );
    my %theme_assets  = %{$self->_resolve_theme_assets};

    my $layout_args = {
        isRootSSO => $self->isRootSSO,
        flash => $self->flash,
        content => $inner_content,
        client_mac => $self->current_mac,
        client_ip => $self->current_ip,
        title => $self->title,
        %theme_assets,
        profile => $profile,
        lang => $self->session->{lang},
        %saved_fields,
    };

    if(isenabled($Config{captive_portal}{expose_fingerbank_info_all_templates})) {
        $layout_args->{fingerbank_info} = pf::node::fingerbank_info($self->current_mac, $self->root_module->node_info);
    }

    $args->{layout} //= $TRUE;
    $args->{raw} //= $FALSE;
    if($args->{raw}){
        $args->{layout} = $FALSE;
    }

    my $content = $args->{layout} ? $self->_render('layout.html', $layout_args) : $inner_content;

    $self->template_output($content);

    $self->empty_flash();
}

=head2 _render

Render a template using Template Toolkit.

=cut

sub _render {
    my ($self, $template, $args) = @_;
    $template = $self->profile->getLocalizedTemplate($template);

    if(defined($args->{title})){
        $self->title($args->{title});
    }

    # define list method to return new list of odd numbers only
    $args->{ i18n } = sub {
        return $self->i18n(@_);
    };
    $args->{ i18n_format } = sub {
        return $self->i18n_format(@_);
    };
    $args->{ duration_str } = sub {
        return $self->duration_str(@_);
    };

    get_logger->debug(sub { "Previous : ". ($self->previous_module_id // "undef") . ", Current module : " . ($self->current_module_id // "undef") });
    $self->detect_first_action();
    $args->{ show_restart } //= $self->session->{action_made};

    # Expose current module in all templates
    $args->{current_module} = $self->current_module;

    # Expose the preregistration flag in all templates
    $args->{preregistration} = $self->preregistration;

    # Expose the application
    $args->{application} = $self;

    my $processor = Template::AutoFilter->new($self->_template_toolkit_options($args));

    my $output = '';
    $processor->process($template, $args, \$output) || die("Can't generate template $template: ".$processor->error."Error : ".$@);

    return $output;
}

sub _template_toolkit_options {
    my ($self, $args) = @_;
    my $options = {
        AUTO_FILTER => 'html',
        RELATIVE => 1,
        PRE_PROCESS => 'macros.inc',
        INCLUDE_PATH => $self->profile->{_template_paths},
        ENCODING => 'utf8',
        COMPILE_DIR => $install_dir . "/var/tt_compile_cache",
        COMPILE_EXT => '.compiled.template',
    };
    if($args->{raw}){
        $options->{AUTO_FILTER} = 'none';
        delete $options->{PRE_PROCESS};
    }
    return $options;
}

=head2 redirect

Create a response that will redirect the user

=cut

sub redirect {
    my ($self, $url, $code) = @_;
    $self->detect_first_action();
    $self->template_output($url);
    $self->response_code($code || 302);
}

=head2 i18n

Internationalize a string

=cut

sub i18n {
    my ( $self, $msgid ) = @_;

    return pf::web::i18n($msgid);
}

=head2 ni18n

Internationalize a string that can be singular/plural

=cut

sub ni18n {
    my ( $self, $singular, $plural, $category ) = @_;

    return pf::web::n18n($singular, $plural, $category);
}

=head2 i18n_format

Pass message id through gettext then sprintf it.

=cut

sub i18n_format {
    my ( $self, $msgid, @args ) = @_;
    return pf::web::i18n_format($msgid, @args);
}

=head2 duration_str

Format an amount of seconds, such as a time balance, in days, hours and
minutes (93784 is "1d 2h 3m"), or in seconds below a minute ("45s").

Also available to the templates as C<duration_str(seconds)>.

=cut

sub duration_str {
    my ( $self, $seconds ) = @_;
    $seconds = int($seconds // 0);
    my $days = int($seconds / 86400);
    my $hours = int(($seconds % 86400) / 3600);
    my $minutes = int(($seconds % 3600) / 60);
    my @parts;
    push @parts, $days . $self->i18n("d") if $days;
    push @parts, $hours . $self->i18n("h") if $hours;
    push @parts, $minutes . $self->i18n("m") if $minutes;
    push @parts, ($seconds % 60) . $self->i18n("s") unless @parts;
    return join(' ', @parts);
}

=head2 error

Create the template for an error

=cut

sub error {
    my ($self, $message) = @_;
    $self->render("error.html", {message => $message, title => "An error occured"});
}

=head2 empty_flash

Empty the flash

=cut

sub empty_flash {
    my ($self) = @_;
    if($self->user_session){
        $self->user_session->{flash} = {};
    }
    else {
        get_logger->warn("There is no user session in this request. Cannot delete its flash");
    }
}

=head2 flash

Access the flash

=cut

sub flash {
    my ($self) = @_;
    if($self->user_session){
        $self->user_session->{flash} //= {};
        return $self->user_session->{flash};
    }
    else {
        get_logger->warn("There is no user session in this request. Cannot create its flash. The flash will only exist for this request.");
        return {};
    }
}

=head2 reset_session

Reset the session except for attributes that are not related to the device state

=cut

sub reset_session {
    my ($self) = @_;
    my @ignore = qw(lang destination_url client_mac client_ip);
    foreach my $key (keys %{$self->session}){
        next if(any { $key eq $_ } @ignore);
        delete $self->session->{$key};
    }
    if(pf::activation::activation_has_entry($self->session->{client_mac},'sms')){
        pf::activation::invalidate_codes_for_mac($self->session->{client_mac}, "sms");
    }
}

=head2 preregistration

Whether or not we are currently doing pre-registration

=cut

sub preregistration {
    my ($self) = @_;
    return isenabled($self->profile->{_preregistration});
}

=head2 isRootSSO

return $TRUE if the root module ia a RootSSO

=cut

sub isRootSSO {
    my ($self) = @_;
    my $root_module = $self->root_module;
    return defined $root_module && $root_module->isa("captiveportal::DynamicRouting::Module::RootSSO")
}

=head2 _resolve_theme_assets

Resolve theme_path, logo and background_url in a single filesystem pass.
Fallback order: profile-specific → default profile. Returns undef for
theme_path and background_url if neither exists (no /common fallback).

=cut

sub _resolve_theme_assets {
    my ($self) = @_;
    my $profile_name = $self->profile->name;
    my @names = ($profile_name);
    push @names, 'default' if $profile_name ne 'default';

    my %assets = (
        theme_path     => undef,
        logo           => undef,
        background_url => undef,
    );

    # //= assigns only when still undef, so the first match (own profile) wins
    for my $name (@names) {
        my $base = "$captiveportal_profile_templates_path/$name";
        $assets{theme_path}     //= "/profile-templates/$name/theme.css"     if -f "$base/theme.css" && -s "$base/theme.css";
        $assets{logo}           //= "/profile-templates/$name/logo.png"       if -f "$base/logo.png";
        $assets{background_url} //= "/profile-templates/$name/background.png" if -f "$base/background.png";
    }

    # absolute fallback to config for a logo. 
    $assets{logo}           //= $self->profile->getLogo;  # config value

    return \%assets;
}

=head2 isPortalSSO

return $TRUE if the root module is a SponsorSSO or a StatusSSO (specialisations of RootSSO, so isRootSSO is also true)

=cut

sub isPortalSSO {
    my ($self) = @_;
    my $root_module = $self->root_module;
    return defined $root_module && $root_module->isa("captiveportal::DynamicRouting::Module::PortalSSO")
}

=head2 isSponsorSSO

return $TRUE if the root module is a SponsorSSO

=cut

sub isSponsorSSO {
    my ($self) = @_;
    my $root_module = $self->root_module;
    return defined $root_module && $root_module->isa("captiveportal::DynamicRouting::Module::SponsorSSO")
}

=head1 AUTHOR

Inverse inc. <info@inverse.ca>

=head1 COPYRIGHT

Copyright (C) 2005-2026 Inverse inc.

=head1 LICENSE

This program is free software; you can redistribute it and/or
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

__PACKAGE__->meta->make_immutable unless $ENV{"PF_SKIP_MAKE_IMMUTABLE"};

1;

