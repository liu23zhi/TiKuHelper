const {test}=require('node:test')
const assert=require('node:assert/strict')
const path=require('node:path')
const root=process.env.TIKU_PROJECT_ROOT||path.resolve(__dirname,'../..')
const {evaluateAudit,evaluateAudits}=require(path.join(root,'scripts/ci/check-audit.cjs'))
const policy=require(path.join(root,'scripts/ci/audit-policy.json'))
function evaluate(report,policy={schemaVersion:1,failAt:'high',exceptions:[]},exit=0){
 return evaluateAudit(report,policy,exit)
}
function report(severity){
 const counts={info:0,low:0,moderate:0,high:0,critical:0,total:0}
 const vulnerabilities={}
 if(severity){counts[severity]=1;counts.total=1;vulnerabilities.fixture={name:'fixture',severity,via:[],nodes:['node_modules/fixture'],range:'*'}}
 return {auditReportVersion:2,vulnerabilities,metadata:{vulnerabilities:counts}}
}
test('a complete clean audit passes',()=>assert.equal(evaluate(report()).decision,'pass'))
test('moderate findings remain visible but do not cross the high threshold',()=>{
 const result=evaluate(report('moderate'),undefined,1)
 assert.equal(result.decision,'pass');assert.equal(result.counts.moderate,1)
})
test('high risk blocks the gate',()=>assert.equal(evaluate(report('high'),undefined,1).decision,'block'))
test('critical risk blocks the gate',()=>assert.equal(evaluate(report('critical'),undefined,1).decision,'block'))
test('registry errors are not interpreted as a clean report',()=>{
 assert.throws(()=>evaluate({error:{code:'ENOTFOUND'}}),/valid audit report/)
})
test('missing metadata fails closed',()=>{
 assert.throws(()=>evaluate({auditReportVersion:2,vulnerabilities:{}}),/valid audit report/)
})
test('unknown severities fail closed',()=>{
 const data=report('high');data.vulnerabilities.fixture.severity='unknown'
 assert.throws(()=>evaluate(data,undefined,1),/severity/)
})
test('mismatched package counts fail closed',()=>{
 const data=report();data.metadata.vulnerabilities.total=1
 assert.throws(()=>evaluate(data),/count/)
})
test('npm transport and report exit inconsistencies fail closed',()=>{
 assert.throws(()=>evaluate(report(),undefined,2),/npm exit/)
 assert.throws(()=>evaluate(report(),undefined,1),/npm exit/)
})
test('unapproved exceptions cannot waive findings',()=>{
 assert.throws(()=>evaluate(report('high'),{schemaVersion:1,failAt:'high',exceptions:['*']},1),/exception/)
})

function audit(severity){
 return {report:report(severity),status:severity?1:0}
}
test('only production high and critical findings block under the repository policy',()=>{
 for(const severity of ['info','low','moderate','high','critical']){
  const result=evaluateAudits(audit(severity),audit(severity),policy)
  assert.equal(result.decision,['high','critical'].includes(severity)?'block':'pass')
  assert.deepEqual(result.warnings,[])
 }
})
test('development findings warn even at critical severity without blocking',()=>{
 for(const severity of ['low','moderate','high','critical']){
  const result=evaluateAudits(audit(),audit(severity),policy)
  assert.equal(result.decision,'pass')
  assert.deepEqual(result.warnings,[{package:'fixture',severity}])
 }
})
test('shared packages retain their production severity and warn on additional risk',()=>{
 const result=evaluateAudits(audit('moderate'),audit('critical'),policy)
 assert.equal(result.decision,'pass')
 assert.equal(result.warnings[0].severity,'critical')
 const full=audit('high')
 full.report.vulnerabilities.fixture.nodes.push('node_modules/tool/node_modules/fixture')
 const blocked=evaluateAudits(audit('high'),full,policy)
 assert.equal(blocked.decision,'block')
 assert.equal(blocked.warnings.length,1)
})
test('both reports require a valid response and matching npm exit status',()=>{
 for(const invalid of [{report:{error:{}},status:1},{report:report(),status:1}]){
  assert.throws(()=>evaluateAudits(invalid,audit(),policy),/audit report|npm exit/)
  assert.throws(()=>evaluateAudits(audit(),invalid,policy),/audit report|npm exit/)
 }
})
