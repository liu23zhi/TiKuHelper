const fs = require('node:fs')
const levels = ['info', 'low', 'moderate', 'high', 'critical']
function evaluateAudit(report, policy, npmExit) {
  if (!report || report.error || report.auditReportVersion !== 2
      || !report.vulnerabilities || typeof report.vulnerabilities !== 'object' || Array.isArray(report.vulnerabilities)
      || !report.metadata?.vulnerabilities) throw new Error('Expected a valid audit report v2')
  if (!policy || policy.schemaVersion !== 1 || !levels.includes(policy.failAt)) throw new Error('Invalid audit policy')
  if (!Array.isArray(policy.exceptions) || policy.exceptions.length) throw new Error('Audit exception requires separate approved policy implementation; none are currently accepted')
  const counts = report.metadata.vulnerabilities
  const actual = Object.fromEntries(levels.map(x => [x, 0]))
  const packages = Object.entries(report.vulnerabilities).map(([name, entry]) => {
    if (!entry || !levels.includes(entry.severity)) throw new Error('Unknown audit severity')
    actual[entry.severity] += 1
    return { package: name, severity: entry.severity }
  })
  const total = packages.length
  for (const key of levels) {
    if (!Number.isInteger(counts[key]) || counts[key] < 0 || counts[key] !== actual[key]) throw new Error('Inconsistent audit count')
  }
  if (!Number.isInteger(counts.total) || counts.total !== total) throw new Error('Inconsistent audit total count')
  if (![0, 1].includes(npmExit) || (npmExit === 0) !== (total === 0)) throw new Error('Unexpected npm exit status for audit result')
  const blocked = packages.filter(x => levels.indexOf(x.severity) >= levels.indexOf(policy.failAt))
  return { decision: blocked.length ? 'block' : 'pass', counts: { ...counts }, threshold: policy.failAt, blocked }
}

function evaluateAudits(production, full, policy) {
  const result = evaluateAudit(production.report, policy, production.status)
  const all = evaluateAudit(full.report, policy, full.status)
  // 同一个包可能同时出现在生产和开发依赖中，不能直接相减两个报告的分级计数。
  const warnings = []
  for (const [name, entry] of Object.entries(full.report.vulnerabilities)) {
    const prod = production.report.vulnerabilities[name]
    if (!prod || levels.indexOf(entry.severity) > levels.indexOf(prod.severity)
        || entry.nodes?.some(node => !prod.nodes?.includes(node))) {
      warnings.push({ package: name, severity: entry.severity })
    }
  }
  return { ...result, fullCounts: all.counts, warnings }
}

function readAudit(file, status) {
  if (!/^\d+$/.test(status)) throw new Error('Invalid npm exit status')
  return { report: JSON.parse(fs.readFileSync(file, 'utf8')), status: Number(status) }
}

if (require.main === module) {
  try {
    const args = process.argv.slice(2)
    if (args.length !== 8 || args[0] !== '--production' || args[3] !== '--full' || args[6] !== '--policy') {
      throw new Error('Usage: check-audit.cjs --production REPORT STATUS --full REPORT STATUS --policy POLICY')
    }
    const result = evaluateAudits(readAudit(args[1], args[2]), readAudit(args[4], args[5]), JSON.parse(fs.readFileSync(args[7], 'utf8')))
    console.log(JSON.stringify(result, null, 2))
    if (result.warnings.length) {
      console.log(`::warning::包含开发依赖后，有 ${result.warnings.length} 个包新增风险或风险等级升高。详见全量审计报告。`)
    }
    process.exitCode = result.decision === 'pass' ? 0 : 1
  } catch (error) {
    console.error('Audit gate error: ' + error.message)
    process.exitCode = 2
  }
}
module.exports = { evaluateAudit, evaluateAudits }
