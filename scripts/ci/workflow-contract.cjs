const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const root = process.env.TIKU_PROJECT_ROOT || path.resolve(__dirname, '../..')
const yaml = require(require.resolve('js-yaml', { paths: [path.join(root, 'web')] }))

function workflow(name = 'ci') {
  return yaml.load(fs.readFileSync(path.join(root, '.github/workflows', name + '.yml'), 'utf8'))
}

// Test the actual job and step, not a matching comment or a later job in the YAML.
function requiredStep(job, matches, description) {
  const found = job.steps.filter(matches)
  assert.equal(found.length, 1, description)
  const step = found[0]
  assert.equal(step.if, undefined, description + ' must be unconditional')
  assert.equal(step['continue-on-error'], undefined, description + ' must propagate failures')
  return step
}

function command(job, text) {
  return requiredStep(job, step => step.run?.trim() === text, text)
}

function checkIntegration(script, runner) {
  const { 'service-integration': integrationJob } = workflow('ci').jobs
  const install = command(integrationJob, 'npm ci --prefix web')
  const modules = command(integrationJob, 'go mod download')
  const integration = command(integrationJob, 'npm run --prefix web ' + script)
  assert.ok(integrationJob.steps.indexOf(modules) < integrationJob.steps.indexOf(integration), 'prepare Go modules before offline integration')
  assert.ok(integrationJob.steps.indexOf(install) < integrationJob.steps.indexOf(integration))
  const { scripts } = JSON.parse(fs.readFileSync(path.join(root, 'web/package.json'), 'utf8'))
  assert.equal(scripts[script], 'node scripts/' + runner)
}

module.exports = { root, workflow, requiredStep, command, checkIntegration }
