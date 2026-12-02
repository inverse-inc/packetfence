const TheView = () => import(/* webpackChunkName: "Status" */ './_components/TheView')

export default [
  {
    path: 'flow_exporters',
    name: 'statusFlowExporters',
    component: TheView,
    meta: {
      can: 'read switches',
      isFailRoute: true
    }
  }
]
