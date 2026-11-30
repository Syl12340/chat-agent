param(
    [ValidateRange(1024, 65535)][int]$LocalPort = 19991,
    [string]$Server = $env:CHAT_PROD_SSH_TARGET
)

if ($Server -notmatch '^[A-Za-z0-9][A-Za-z0-9_.@-]*$') { throw 'Set -Server or CHAT_PROD_SSH_TARGET to an OpenSSH alias or user@host.' }
# Keep this terminal open. Ctrl+C closes the tunnel without stopping the service.
ssh -N -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -o ServerAliveCountMax=3 -L "127.0.0.1:${LocalPort}:127.0.0.1:9991" $Server
exit $LASTEXITCODE
