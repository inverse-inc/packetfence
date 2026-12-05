// Flow visibility: the pfflow_receiver maintenance task, the Network
// Communication and Flow Exporters views.
//   make test CONFIG_FILE=cypress/config/cypress.config-flow-visibility.js
// no visible element of the namespace (hidden or absent)
const notVisible = namespace => cy.get('body').should($body => {
  expect($body.find(`*[data-namespace="${namespace}"]:visible`), namespace).to.have.length(0)
})

describe('Flow visibility', () => {
  const task = '/api/v1/config/maintenance_task/pfflow_receiver'
  let original

  before(() => {
    cy.requestAsSystem({ method: 'GET', url: task }).then(response => {
      const { sflow_listen, netflow_listen, output, health_port } = response.body.item
      original = { sflow_listen, netflow_listen, output, health_port }
    })
  })

  after(() => {
    cy.requestAsSystem({ method: 'PATCH', url: task, body: original })
  })

  beforeEach(() => {
    cy.pfSystemLogin()
  })

  it('shows the fields of the pfflow_receiver task', () => {
    cy.intercept('GET', `${task}*`).as('getTask')
    cy.visit('/admin#/configuration/maintenance_task/pfflow_receiver')
    cy.wait('@getTask')
    for (const namespace of ['sflow_listen', 'netflow_listen', 'output', 'health_port']) {
      cy.get(`*[data-namespace="${namespace}"]`).first().should('be.visible')
    }
    // the settings of the pfflow task are not shown here
    notVisible('read_topic')
    cy.contains('when the collector runs on this server, or in a cluster').should('be.visible')
  })

  it('refuses an invalid listen address with the server error', () => {
    cy.intercept('GET', `${task}*`).as('getTask')
    cy.intercept({ method: /PATCH|PUT/, url: `${task}*` }).as('saveTask')
    cy.visit('/admin#/configuration/maintenance_task/pfflow_receiver')
    cy.wait('@getTask')
    cy.get('input[data-namespace="sflow_listen"]').first().type('{selectAll}{del}bogus')
    cy.contains('button', 'Save').click()
    cy.wait('@saveTask').its('response.statusCode').should('eq', 422)
    // shown in a notification (as for every form of the admin)
    cy.contains('.notifications-toasts .notification-message', 'expected an IPv4 address and a port').should('be.visible')
  })

  it('saves a valid listen address', () => {
    cy.intercept('GET', `${task}*`).as('getTask')
    cy.intercept({ method: /PATCH|PUT/, url: `${task}*` }).as('saveTask')
    cy.visit('/admin#/configuration/maintenance_task/pfflow_receiver')
    cy.wait('@getTask')
    cy.get('input[data-namespace="sflow_listen"]').first().type('{selectAll}{del}0.0.0.0:6344,[::]:6344')
    cy.contains('button', 'Save').click()
    cy.wait('@saveTask').its('response.statusCode').should('eq', 200)
    cy.requestAsSystem({ method: 'GET', url: task }).its('body.item.sflow_listen').should('eq', '0.0.0.0:6344,[::]:6344')
  })

  it('no longer shows the listen addresses in the pfflow task', () => {
    cy.intercept('GET', '/api/v1/config/maintenance_task/pfflow*').as('getPfflow')
    cy.visit('/admin#/configuration/maintenance_task/pfflow')
    cy.wait('@getPfflow')
    cy.get('input[data-namespace="read_topic"]').first().should('be.visible')
    notVisible('sflow_listen')
    notVisible('netflow_listen')
  })

  it('lists the communications of the nodes with the new endpoint', () => {
    cy.intercept('POST', '/api/v1/nodes/network_communications').as('communications')
    cy.intercept('POST', '/api/v1/nodes/fingerbank_communications').as('deprecated')
    cy.visit('/admin#/status/network_communication')
    cy.wait('@communications', { timeout: 30000 }).then(({ response }) => {
      expect(response.statusCode).to.eq(200)
      expect(response.body).to.have.property('items')
    })
    cy.get('@deprecated.all').should('have.length', 0)
  })

  it('lists the flow exporters', () => {
    cy.intercept('GET', '/api/v1/flow_exporters*').as('exporters')
    cy.visit('/admin#/status/flow_exporters')
    cy.wait('@exporters').then(({ response }) => {
      expect(response.statusCode).to.eq(200)
      for (const item of response.body.items) {
        cy.contains(item.switch_id).should('be.visible')
      }
    })
  })
})
