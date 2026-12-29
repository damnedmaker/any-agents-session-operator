# A git server over HTTP for case-untrusted.sh: git http-backend on the repositories in
# /tmp/repos. Anyone may fetch; a push needs the made-up write token, as on a hosted repository.
use strict;
use warnings;
use IO::Socket::INET;
use IPC::Open2;

my $server = IO::Socket::INET->new(LocalPort => 8080, Listen => 16, ReuseAddr => 1) or die "listen: $!";
while (my $client = $server->accept) {
    my ($method, $target) = (<$client> // '') =~ /^(\S+) (\S+)/ or next;
    my %header;
    while (defined(my $line = <$client>)) {
        last if $line =~ /^\r?\n$/;
        $header{lc $1} = $2 if $line =~ /^([^:]+):\s*(.*?)\r?$/;
    }
    my ($path, $query) = split /\?/, $target, 2;
    $query //= '';
    my $body = '';
    read($client, $body, $header{'content-length'}) if $header{'content-length'};
    if ("$path?$query" =~ /receive-pack/ && ($header{authorization} // '') ne 'Bearer made-up-write-token') {
        print $client "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Basic realm=git\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
        close $client;
        next;
    }
    local @ENV{qw(GIT_PROJECT_ROOT GIT_HTTP_EXPORT_ALL REQUEST_METHOD PATH_INFO QUERY_STRING CONTENT_TYPE
        CONTENT_LENGTH HTTP_CONTENT_ENCODING GIT_PROTOCOL)} = ('/tmp/repos', 1, $method, $path, $query,
        $header{'content-type'} // '', length $body, $header{'content-encoding'} // '', $header{'git-protocol'} // '');
    my $pid = open2(my $out, my $in, 'git', 'http-backend');
    print $in $body;
    close $in;
    my $answer = do { local $/; <$out> } // '';
    waitpid $pid, 0;
    my ($head, $content) = split /\r?\n\r?\n/, $answer, 2;
    $head //= '';
    my $status = $head =~ s/^Status: (.*?)\r?$//m ? $1 : '200 OK';
    my @fields = grep { length } split /\r?\n/, $head;
    print $client join("\r\n", "HTTP/1.1 $status", @fields, 'Content-Length: ' . length($content // ''),
        'Connection: close', '', ''), $content // '';
    close $client;
}
