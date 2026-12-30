# Run from the repository root in a dedicated powershell.exe -NoProfile process.
param(
    [Parameter(Mandatory)][guid]$InstanceId,
    [ValidateRange(1,65535)][int]$Port = 55432,
    [switch]$GeneratedCoverage
)

$ErrorActionPreference = 'Stop'
if ($InstanceId -eq [guid]::Empty) { throw 'A registered disposable instance ID is required.' }
# Scrub inherited libpq/pgx settings, including services, hostaddr, options,
# passfiles and administrator passwords. Do not pass integration flags to unit tests.
Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_)' } |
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
        $env:DB_PASSWORD = $passwords[0]
        if (!$WithoutProvisioner) { $env:AUTHDOCK_TEST_PROVISIONER_PASSWORD = $passwords[1] }
        $env:AUTHDOCK_TEST_LIFECYCLE_PASSWORD = $passwords[2]
        & go.exe test -count=1 -v -race -ldflags=-linkmode=external @Options ./internal/database |
            Tee-Object -Variable results
        if ($LASTEXITCODE -or ($results -match '--- SKIP:')) { throw 'Tests failed or skipped.' }
        foreach ($test in $Required) {
            if (!($results -match "^\s*--- PASS: Test$test ")) { throw "Missing PASS for Test$test" }
        }
    } finally {
        Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_PROVISIONER_PASSWORD,
            Env:AUTHDOCK_TEST_LIFECYCLE_PASSWORD -ErrorAction SilentlyContinue
    }
}

$passwords = @()
$adminPassword = $null
try {
    foreach ($role in 'authdock_runtime','authdock_test_provisioner','authdock_test_lifecycle') {
        $secret = Read-Host "Password for $role" -AsSecureString
        try { $passwords += [System.Net.NetworkCredential]::new('', $secret).Password }
        finally { $secret.Dispose() }
    }
    foreach ($value in $passwords) {
        if ([string]::IsNullOrWhiteSpace($value)) { throw 'Missing restricted password.' }
    }
    if ($passwords[0] -ceq $passwords[1] -or $passwords[0] -ceq $passwords[2] -or
        $passwords[1] -ceq $passwords[2]) { throw 'The three restricted roles require different passwords.' }
    $adminPassword = Read-Host 'Password for postgres' -AsSecureString
    if (!$adminPassword.Length) { throw 'Missing administrator password.' }
    Write-Output "Lifecycle run ID = $runID"
    Invoke-TestAdmin -f db/test/preflight.sql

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
    Invoke-TestAdmin -f db/test/lifecycle_fixture.sql

    $env:AUTHDOCK_TEST_POSTGRES = '1'
    $env:AUTHDOCK_TEST_TENANT_TX = '1'
    $env:AUTHDOCK_TEST_AUTHORIZATION = '1'
    $env:AUTHDOCK_TEST_PROVISIONING = '1'
    $coverage = @('-coverprofile=coverage.out')
    if ($GeneratedCoverage) { $coverage = @('-coverpkg=./internal/database/internal/dbgen') }
    Invoke-DatabaseTests -Options $coverage -Required @('PostgresConnectivity','TenantTransactions',
        'ApplicationRepository','Authorization','Provisioning','LifecycleDestination','Lifecycle',
        'Lifecycle/serialized_transitions','LifecycleRevocation')

    try {
        Invoke-TestAdmin -v grant_step=revoke -f db/test/lifecycle_grant.sql
        $env:AUTHDOCK_TEST_LIFECYCLE = 'revoked'
        Invoke-DatabaseTests -Options @('-run','^TestLifecycleRevocation$') -Required @('LifecycleRevocation') -WithoutProvisioner
    } finally {
        Invoke-TestAdmin -v grant_step=restore -f db/test/lifecycle_grant.sql
    }
    Invoke-TestAdmin -f db/test/verify_provisioning.sql -f db/test/verify_lifecycle.sql
    Write-Output "Verified run ID = $runID"
} finally {
    if ($adminPassword) { $adminPassword.Dispose() }
    $passwords = $value = $null
    Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_)' } |
        ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
}
