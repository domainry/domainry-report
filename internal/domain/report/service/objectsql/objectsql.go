package objectsql

import queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"

var NormalizeParameters = queryobjectsql.NormalizeParameters
var NormalizeDeclaredParameters = queryobjectsql.NormalizeDeclaredParameters
var SafeCrossTenantAggregatePlan = queryobjectsql.SafeCrossTenantAggregatePlan
var ExpressionHasAggregate = queryobjectsql.ExpressionHasAggregate
var CompileReportObjectSQL = queryobjectsql.Compile
var DiscoverReportObjectSQLSources = queryobjectsql.DiscoverSources
var ReportObjectSQLPlanSingleRow = queryobjectsql.PlanSingleRow

const (
	ReportObjectSQLDefaultLimitRows = queryobjectsql.DefaultLimitRows
	ReportObjectSQLMaximumLimitRows = queryobjectsql.MaximumLimitRows
)
