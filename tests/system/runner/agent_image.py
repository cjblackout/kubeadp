"""What the agent image contains (stdlib only).

The runtime stage of docker/kubeadp-agent/Dockerfile (debian:trixie-slim)
installs git, curl, ca-certificates, procps, rsync, gcc, libc6-dev, make,
pkg-config, openssh-client, patch, less and git-lfs, plus node/npm/npx, the
engines (opencode, claude, agy) and kubeadp-agent / kubeadp-cli. python3,
python and sqlite3 are NOT in the base image (python3 only via the optional
/opt/tools volume), and neither base64 nor ps are part of what the suite runs
in the pod: file and database reads come out through node / cat and are
base64-encoded and sqlite-queried on the runner side (see runner/longrun).

exec_in_pod must know this: a command whose program is not in the image is an
error at once ("executable file not found in $PATH"), not a timeout.
"""

from truth import ClusterError

# Programs the suite relies on being in the agent image.
PRESENT = frozenset({
    "sh", "bash", "node", "git", "grep", "sed", "awk", "cat", "curl",
    "claude", "npm", "npx", "opencode", "agy", "kubeadp-agent",
    "kubeadp-cli", "git-lfs", "rsync", "ssh", "echo", "ls", "cp", "mv",
    "rm", "touch", "mkdir", "head", "tail", "wc", "sort", "uniq", "tr",
    "cut", "diff", "date", "env", "true", "false", "test", "sleep", "tee",
    "xargs", "find",
})

# NOT in the base agent image: a command that names one of these is an error
# at once, the way kubectl exec answers "executable file not found in $PATH".
ABSENT = frozenset({
    "python", "python2", "python3",
    "sqlite", "sqlite3",
    "base64", "ps",
})


def program(command):
    """The program a kubectl-exec command runs (the first argv element)."""
    if isinstance(command, (list, tuple)):
        return command[0] if command else ""
    parts = str(command).split()
    return parts[0] if parts else ""


def check(command):
    """Raise ClusterError at once when the command's program is not in the
    image. Programs that are neither known-present nor known-absent are left
    to the pod (the rule names only what the image does and does not have)."""
    p = program(command)
    if p in ABSENT:
        raise ClusterError(
            'exec: "%s": executable file not found in $PATH' % p)
    return p
