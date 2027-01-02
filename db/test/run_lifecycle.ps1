# Run from the repository root in a dedicated powershell.exe -NoProfile process.
param(
    [Parameter(Mandatory)][guid]$InstanceId,
    [Parameter(Mandatory)][ValidateRange(1,65535)][int]$Port,
    [switch]$GeneratedCoverage
)

$ErrorActionPreference = 'Stop'
if ($InstanceId -eq [guid]::Empty) { throw 'A registered disposable instance ID is required.' }
# Scrub inherited libpq/pgx settings, including services, hostaddr, options,
# passfiles and administrator passwords. Do not pass integration flags to unit tests.
Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_|ROUTING_DB_)' } |
    ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
$runID = [guid]::NewGuid().ToString()
$adminArgs = @('-X', '-w', '-d',
    "host=127.0.0.1 hostaddr=127.0.0.1 port=$Port user=postgres dbname=authdock_tx_test connect_timeout=5",
    '-v', 'ON_ERROR_STOP=1', '-v', 'expected_host=127.0.0.1', '-v', "expected_port=$Port",
    '-v', "instance_id=$InstanceId", '-v', "run_id=$runID")

function Invoke-TestAdmin {
    try {
        $env:PGPASSWORD = [System.Net.NetworkCredential]::new('', $adminPassword).Password
        & psql.exe @adminArgs @args
        if ($LASTEXITCODE) { throw 'Disposable database administrator check or SQL command failed.' }
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
}

function Invoke-DatabaseTests([string[]]$Options, [string[]]$Required, [switch]$WithoutProvisioner) {
    try {
        $env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', $passwords[0]).Password
        if ($env:AUTHDOCK_TEST_ROUTING -eq '1' -and !$WithoutProvisioner) {
            $env:ROUTING_DB_PASSWORD = [System.Net.NetworkCredential]::new('', $passwords[4]).Password
        }
        if (!$WithoutProvisioner) {
            $env:AUTHDOCK_TEST_PROVISIONER_PASSWORD = [System.Net.NetworkCredential]::new('', $passwords[1]).Password
            $env:AUTHDOCK_TEST_INVITER_PASSWORD = [System.Net.NetworkCredential]::new('', $passwords[3]).Password
        }
        $env:AUTHDOCK_TEST_LIFECYCLE_PASSWORD = [System.Net.NetworkCredential]::new('', $passwords[2]).Password
        & go.exe test -count=1 -v -race -ldflags=-linkmode=external @Options ./internal/database |
            Tee-Object -Variable results
        if ($LASTEXITCODE -or ($results -match '--- (SKIP|FAIL):') -or
            @($results -cmatch '^PASS$').Count -ne 1 -or
            @($results -cmatch '^ok\s+\S+/internal/database\s').Count -ne 1) {
            throw 'Tests failed, skipped or incomplete.'
        }
        foreach ($test in $Required) {
            if (@($results -cmatch "^\s*--- PASS: Test$test ").Count -ne 1) {
                throw "Expected exactly one PASS for Test$test"
            }
        }
    } finally {
        Remove-Item Env:ROUTING_DB_PASSWORD, Env:DB_PASSWORD, Env:AUTHDOCK_TEST_PROVISIONER_PASSWORD,
            Env:AUTHDOCK_TEST_LIFECYCLE_PASSWORD, Env:AUTHDOCK_TEST_INVITER_PASSWORD -ErrorAction SilentlyContinue
    }
}

$passwords = @()
$adminPassword = $null
try {
    foreach ($role in 'authdock_runtime','authdock_test_provisioner','authdock_test_lifecycle','authdock_test_inviter','authdock_test_router','postgres') {
        $passwords += Read-Host "Password for $role" -AsSecureString
    }
    $adminPassword = $passwords[5]
    # Keep plaintext comparisons local to this invocation and release them
    # before launching any subprocess. Passwords remain SecureStrings here.
    & {
        $distinct = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        try {
            foreach ($secret in $passwords) {
                $value = [System.Net.NetworkCredential]::new('', $secret).Password
                if ([string]::IsNullOrWhiteSpace($value)) { throw 'Missing database password.' }
                if (!$distinct.Add($value)) { throw 'All six database roles require different passwords.' }
            }
        } finally {
            $distinct.Clear()
            $value = $null
        }
    }
    Write-Output "Lifecycle run ID = $runID"
    Invoke-TestAdmin -f db/test/preflight.sql
    try {
        $env:PGPASSWORD = [System.Net.NetworkCredential]::new('', $passwords[4]).Password
        $router = "host=127.0.0.1 hostaddr=127.0.0.1 port=$Port user=authdock_test_router dbname=authdock_tx_test connect_timeout=5"
        $session = & psql.exe -X -w -qAt -d $router -v ON_ERROR_STOP=1 -v expected_host=127.0.0.1 `
            -v "expected_port=$Port" -v "instance_id=$InstanceId" -f db/test/router_session.sql
        if ($LASTEXITCODE -or ($session -join '') -cne 'PASS router session') { throw 'Router session failed.' }
        Write-Output $session
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }

    if (!$GeneratedCoverage) {
        $packages = & go.exe list ./... | Where-Object { $_ -notmatch '/internal/database$' }
        if ($LASTEXITCODE -or !$packages) { throw 'Package discovery failed.' }
        & go.exe test -count=1 -v -race -ldflags=-linkmode=external -cover @packages | Tee-Object -Variable offline
        if ($LASTEXITCODE -or ($offline -match '--- SKIP:')) { throw 'Unit tests failed or skipped.' }
    }
    $env:DB_PORT = "$Port"
    $env:DB_NAME = 'authdock_tx_test'
    $env:AUTHDOCK_TEST_INSTANCE_ID = "$InstanceId"
    $env:AUTHDOCK_TEST_RUN_ID = $runID
    $env:AUTHDOCK_TEST_LIFECYCLE = '1'
    Invoke-DatabaseTests -Options @('-run','^TestLifecycleDestination$') -Required @('LifecycleDestination')
    foreach ($check in 'privileges','lifecycle') {
        $file = if ($check -eq 'privileges') { 'routing_privileges' } else { 'routing' }
        $result = Invoke-TestAdmin -qAt -f "db/test/$file.sql"
        if (($result -join '') -cne "PASS routing $check") { throw "Missing routing $check verification." }
        Write-Output $result
    }
    Invoke-TestAdmin -f db/test/invitation_privileges.sql
    Invoke-TestAdmin -f db/test/lifecycle_fixture.sql -f db/test/invitation_fixture.sql

    $env:AUTHDOCK_TEST_POSTGRES = '1'
    $env:AUTHDOCK_TEST_TENANT_TX = '1'
    $env:AUTHDOCK_TEST_AUTHORIZATION = '1'
    $env:AUTHDOCK_TEST_PROVISIONING = '1'
    $env:AUTHDOCK_TEST_INVITATIONS = '1'
    $env:AUTHDOCK_TEST_ROUTING = '1'
    $env:ROUTING_DB_USER = 'authdock_test_router'
    $env:ROUTING_DB_MAX_CONNS = '1'
    $coverage = @('-coverprofile=coverage.out')
    if ($GeneratedCoverage) { $coverage = @('-coverpkg=./internal/database/internal/dbgen') }
    Invoke-DatabaseTests -Options $coverage -Required @('PostgresConnectivity','TenantTransactions',
        'ApplicationRepository','Authorization','Provisioning','LifecycleDestination','Lifecycle',
        'Lifecycle/serialized_transitions','LifecycleRevocation','OwnerInvitations',
        'OwnerInvitations/authority,_isolation_and_audit_rollback','OwnerInvitations/owner_and_expiry',
        'OwnerInvitations/competing_operations','OwnerInvitations/suspension_and_cleanup',
        'OwnerInvitations/expiry_under_lock','OwnerInvitations/expiry_during_suspension',
        'OwnerInvitations/ordered_conflicts',
        'Routing','Routing/identity','Routing/acquisition','Routing/shutdown')

    try {
        Invoke-TestAdmin -v grant_step=revoke -f db/test/lifecycle_grant.sql
        $env:AUTHDOCK_TEST_LIFECYCLE = 'revoked'
        Invoke-DatabaseTests -Options @('-run','^TestLifecycleRevocation$') -Required @('LifecycleRevocation') -WithoutProvisioner
    } finally {
        Invoke-TestAdmin -v grant_step=restore -f db/test/lifecycle_grant.sql
    }
    Invoke-TestAdmin -f db/test/verify_provisioning.sql -f db/test/verify_lifecycle.sql -f db/test/verify_invitations.sql
    Write-Output "Verified run ID = $runID"
} finally {
    foreach ($secret in $passwords) { $secret.Dispose() }
    $passwords = $adminPassword = $null
    Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_|ROUTING_DB_)' } |
        ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
}
