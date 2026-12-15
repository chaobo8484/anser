# 等免费额度恢复后补跑端到端验证。
#
# 为什么需要这个脚本：免费模型有额度上限，耗尽时所有端到端测试
# 都会以「Free usage limit reached」失败 —— 那是额度问题，不是
# 代码问题。而额度恢复的时间不可预测，手动盯着不合适。
#
# 这个脚本每次被调度时做一件事：先花一次极小的请求探额度。
# 没恢复就安静退出（不产生日志噪声、不误判为失败）；
# 恢复了就跑完整验证并把结果写进日志。
#
# 关键：探测本身要便宜。用一个「回复 ok」的提示，
# 额度充足时也只消耗几十个 token。

$ErrorActionPreference = 'Stop'

# 从注册表拼 PATH：这个脚本由调度器启动，不继承开发终端的 PATH。
$kM = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey('SYSTEM\CurrentControlSet\Control\Session Manager\Environment')
$kU = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
$mp = $kM.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$up = $kU.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$kM.Close(); $kU.Close()
$env:PATH = [Environment]::ExpandEnvironmentVariables($mp + ';' + $up)

$repo = 'D:\AAA_Dev\agent-team'
$log  = Join-Path $env:TEMP 'anser-e2e-pending.log'
$exe  = Join-Path $env:APPDATA 'npm\node_modules\@opencode\cli\bin\opencode.exe'

if (-not (Test-Path $exe)) {
    Add-Content -Path $log -Value "[$(Get-Date -Format s)] opencode 不可执行，跳过"
    exit 0
}

# 探额度。只看输出里有没有 free-limit 标记。
$probe = & $exe run --format json --auto --standalone --model 'opencode/deepseek-v4.1-flash-free' 'reply with just: ok' 2>&1 | Out-String
if ($probe -match 'free-limit|FreeUsageLimit') {
    # 额度未恢复：安静退出。不写日志 —— 每 20 分钟一条会淹没真正的结果。
    exit 0
}

Add-Content -Path $log -Value "[$(Get-Date -Format s)] 额度已恢复，开始跑端到端验证"

Set-Location $repo
$env:ANSER_E2E = '1'

# 先跑 M2.3 和 M2.4 的新验证，再跑回归。
# 分开跑是为了让日志能明确区分「新功能坏了」和「老功能被改坏了」。
$suites = @(
    @{ Name = 'M2.3 验证闸门'; Args = '-run TestVerifyGate -timeout 30m' },
    @{ Name = 'M2.4 整合节点'; Args = '-run TestIntegrator -timeout 30m' },
    @{ Name = '回归：交接契约'; Args = '-run TestHandoffContract -timeout 15m' },
    @{ Name = '回归：DAG'; Args = '-run "TestDAGExecution|TestDAGSkipOnFailure" -timeout 25m' },
    @{ Name = '回归：并行'; Args = '-run "TestParallelExecution|TestParallelWriteConflict" -timeout 40m' }
)

foreach ($s in $suites) {
    $out = & go test $s.Args.Split(' ') -v . 2>&1 | Out-String
    $code = $LASTEXITCODE
    if ($code -eq 0) {
        Add-Content -Path $log -Value "[$(Get-Date -Format s)] PASS $($s.Name)"
    } else {
        Add-Content -Path $log -Value "[$(Get-Date -Format s)] FAIL $($s.Name)"
        # 失败时把关键行也记下来，否则只有「FAIL」无法定位。
        $out -split "`n" | Where-Object { $_ -match '--- FAIL|status=|错误|Error:|expected|应该' } |
            Select-Object -First 20 |
            ForEach-Object { Add-Content -Path $log -Value ('    ' + $_.TrimEnd()) }
    }
}

Add-Content -Path $log -Value "[$(Get-Date -Format s)] 全部跑完"
