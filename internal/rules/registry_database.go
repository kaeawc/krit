package rules

import (
	"fmt"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/rules/api/evidence"
	"github.com/kaeawc/krit/internal/scanner"
)

func registerDatabaseRules() {

	// --- from database.go ---
	{
		r := &DatabaseInstanceRecreatedRule{BaseRule: BaseRule{RuleName: "DatabaseInstanceRecreated", RuleSetName: "resource-cost", Sev: "warning", Desc: "Detects Room.databaseBuilder calls inside regular functions that recreate the database on each invocation."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression", "method_invocation"}, Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !isRoomDatabaseBuilderCallFlat(file, idx) {
					return
				}
				fn, ok := flatEnclosingCallable(file, idx)
				if !ok {
					return
				}
				if hasExactAnnotationFlat(file, fn, "Provides") {
					return
				}
				if hasModuleAnnotatedAncestorFlat(file, fn) {
					return
				}
				if roomBuilderStoredOnceFlat(file, idx, fn) {
					return
				}
				ctx.EmitAt(calleeLine(file, idx), calleeCol(file, idx), "Room.databaseBuilder(...) inside a regular function recreates the database; create it once via @Provides or a singleton holder.")
			},
		})
	}
	{
		r := &DaoNotInterfaceRule{BaseRule: BaseRule{RuleName: "DaoNotInterface", RuleSetName: "database", Sev: "info", Desc: "Detects Room DAOs declared as abstract classes instead of interfaces."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "Dao") {
					return
				}
				if file.FlatHasChildOfType(idx, "interface") {
					return
				}
				name := extractIdentifierFlat(file, idx)
				if name == "" {
					name = "DAO"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx), fmt.Sprintf("@Dao '%s' should be declared as an interface, not an abstract class.", name))
			},
		})
	}
	{
		r := &DaoWithoutAnnotationsRule{BaseRule: BaseRule{RuleName: "DaoWithoutAnnotations", RuleSetName: "database", Sev: "warning", Desc: "Detects Room DAO member functions missing required annotations like @Query, @Insert, @Update, or @Delete."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "Dao") {
					return
				}
				body, _ := file.FlatFindChild(idx, "class_body")
				if body == 0 {
					return
				}
				daoName := extractIdentifierFlat(file, idx)
				if daoName == "" {
					daoName = "DAO"
				}
				for i := 0; i < file.FlatChildCount(body); i++ {
					child := file.FlatChild(body, i)
					if file.FlatType(child) != "function_declaration" {
						continue
					}
					if daoFunctionHasAllowedAnnotationFlat(file, child) {
						continue
					}
					// Concrete helper methods in abstract-class DAOs are legal Room code.
					if functionHasBodyFlat(file, child) {
						continue
					}
					funcName := extractIdentifierFlat(file, child)
					if funcName == "" {
						funcName = "function"
					}
					ctx.EmitAt(file.FlatRow(child)+1, file.FlatCol(child)+1, fmt.Sprintf("@Dao '%s' function '%s' must be annotated with @Query, @Insert, @Update, @Delete, or @Transaction.", daoName, funcName))
				}
			},
		})
	}
	{
		r := &ForeignKeyWithoutOnDeleteRule{BaseRule: BaseRule{RuleName: "ForeignKeyWithoutOnDelete", RuleSetName: "database", Sev: "warning", Desc: "Detects Room @ForeignKey(...) without an onDelete argument; the default NO_ACTION usually leaves stale rows."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression", "constructor_invocation"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				var args uint32
				switch file.FlatType(idx) {
				case "call_expression":
					if !flatCallExpressionNameEquals(file, idx, "ForeignKey") {
						return
					}
					_, args = flatCallExpressionParts(file, idx)
				case "constructor_invocation":
					if annotationConstructorName(file, idx) != "ForeignKey" {
						return
					}
					args, _ = file.FlatFindChild(idx, "value_arguments")
				default:
					return
				}
				if args == 0 {
					return
				}
				if foreignKeyHasOnDeleteArg(file, args) {
					return
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1, "@ForeignKey is missing onDelete; default NO_ACTION leaves stale rows. Set onDelete to CASCADE, RESTRICT, or SET_NULL.")
			},
		})
	}
	{
		r := &RoomConflictStrategyReplaceOnFkRule{BaseRule: BaseRule{RuleName: "RoomConflictStrategyReplaceOnFk", RuleSetName: "database", Sev: "warning", Desc: "Detects @Insert(onConflict = REPLACE) on a Room entity that declares foreign keys; REPLACE deletes and re-inserts, cascading FK deletes."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsCrossFile, Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &JdbcResultSetLeakedFromFunctionRule{BaseRule: BaseRule{RuleName: "JdbcResultSetLeakedFromFunction", RuleSetName: "database", Sev: "warning", Desc: "Detects functions whose declared return type is java.sql.ResultSet; callers almost always forget to close the ResultSet."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"function_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !functionHasBodyFlat(file, idx) {
					return
				}
				if !functionReturnsResultSetFlat(file, idx) {
					return
				}
				name := extractIdentifierFlat(file, idx)
				if name == "" {
					name = "function"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx), fmt.Sprintf("Function '%s' returns ResultSet; callers almost always forget to close it. Accept a (ResultSet) -> R block and call .use {} instead.", name))
			},
		})
	}
	{
		r := &EntityPrimaryKeyNotStableRule{BaseRule: BaseRule{RuleName: "EntityPrimaryKeyNotStable", RuleSetName: "database", Sev: "warning", Desc: "Detects @Entity @PrimaryKey declared as var without autoGenerate = true; mutable primary keys break equals/hashCode."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_parameter", "property_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "PrimaryKey") {
					return
				}
				if !declarationIsVarFlat(file, idx) {
					return
				}
				if entityPrimaryKeyAutoGeneratedFlat(file, idx) {
					return
				}
				if !enclosingEntityClassFlat(file, idx) {
					return
				}
				name := extractIdentifierFlat(file, idx)
				if name == "" {
					name = "primary key"
				}
				ctx.EmitAt(file.FlatRow(idx)+1, file.FlatCol(idx)+1,
					fmt.Sprintf("@PrimaryKey '%s' is declared as var without autoGenerate = true; use val or set autoGenerate = true to keep equals/hashCode stable.", name))
			},
		})
	}
	{
		r := &EntityMutableColumnRule{BaseRule: BaseRule{RuleName: "EntityMutableColumn", RuleSetName: "database", Sev: "info", Desc: "Detects Room @Entity class primary-constructor parameters declared as var, which prevents straightforward copy-on-write."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "Entity") {
					return
				}
				ctor, _ := file.FlatFindChild(idx, "primary_constructor")
				if ctor == 0 {
					return
				}
				className := extractIdentifierFlat(file, idx)
				if className == "" {
					className = "Entity"
				}
				for i := 0; i < file.FlatNamedChildCount(ctor); i++ {
					param := file.FlatNamedChild(ctor, i)
					if param == 0 || file.FlatType(param) != "class_parameter" {
						continue
					}
					if !classParameterIsVarFlat(file, param) {
						continue
					}
					name := extractIdentifierFlat(file, param)
					if name == "" {
						name = "column"
					}
					ctx.EmitAt(file.FlatRow(param)+1, file.FlatCol(param)+1, fmt.Sprintf("@Entity '%s' column '%s' should be declared as `val` to support copy-on-write.", className, name))
				}
			},
		})
	}
	{
		r := &RoomExportSchemaDisabledRule{BaseRule: BaseRule{RuleName: "RoomExportSchemaDisabled", RuleSetName: "database", Sev: "warning", Desc: "Detects Room @Database(exportSchema = false); disabling schema export loses migration history."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"class_declaration"}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "Database") {
					return
				}
				if !roomDatabaseExportSchemaDisabledFlat(file, idx) {
					return
				}
				name := extractIdentifierFlat(file, idx)
				if name == "" {
					name = "database"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx), fmt.Sprintf("@Database '%s' sets exportSchema = false; schema history is lost. Set exportSchema = true and configure room.schemaLocation.", name))
			},
		})
	}
	{
		r := &RoomFallbackToDestructiveMigrationRule{BaseRule: BaseRule{RuleName: "RoomFallbackToDestructiveMigration", RuleSetName: "database", Sev: "warning", Desc: "Detects Room database builders calling fallbackToDestructiveMigration outside debug source sets; silent data loss on schema version bump."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression", "method_invocation"}, Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				name := databaseCallName(file, idx)
				if name != "fallbackToDestructiveMigration" &&
					name != "fallbackToDestructiveMigrationFrom" &&
					name != "fallbackToDestructiveMigrationOnDowngrade" {
					return
				}
				if !sourceImportsOrMentions(file, "androidx.room") {
					return
				}
				if isDebugSourceFile(projectPath(ctx, file.Path)) || isTestSupportFile(ctx, file.Path) {
					return
				}
				if enclosedInBuildConfigDebugGuard(file, idx) {
					return
				}
				ctx.EmitAt(calleeLine(file, idx), calleeCol(file, idx),
					fmt.Sprintf("Room.%s() drops all user data on a schema version bump; provide a Migration or restrict the call to debug builds.", name))
			},
		})
	}
	{
		r := &RoomEntityChangedMigrationMissingRule{BaseRule: BaseRule{RuleName: "RoomEntityChangedMigrationMissing", RuleSetName: "database", Sev: "warning", Desc: "Detects @Entity columns whose names do not appear in any Room Migration(M, N) declaration in the project."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsCrossFile, Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &RoomRelationWithoutIndexRule{BaseRule: BaseRule{RuleName: "RoomRelationWithoutIndex", RuleSetName: "database", Sev: "warning", Desc: "Detects @Relation(entityColumn = ...) referencing a column that is not declared in the target @Entity's indices."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsCrossFile, Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &SqliteCursorWithoutCloseRule{BaseRule: BaseRule{RuleName: "SqliteCursorWithoutClose", RuleSetName: "database", Sev: "warning", Desc: "Detects SQLiteDatabase rawQuery/query cursors assigned to local properties without .use {} or .close() in the same scope."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"property_declaration"}, Needs: api.NeedsResolver,
			Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				cursorName := extractIdentifierFlat(file, idx)
				if cursorName == "" {
					return
				}
				callIdx, ok := sqliteCursorCallFlat(file, idx)
				if !ok {
					return
				}
				ev := evidence.From(ctx)
				call := ev.Call(callIdx)
				if call == nil {
					return
				}
				fqn, source := ev.ResolveOwner(call)
				if source == evidence.OwnerUnknown || !isSQLiteDatabaseFQN(fqn) {
					return
				}
				if sqliteCursorRHSWrappedInUseFlat(file, idx) {
					return
				}
				if jdbcPreparedStatementHasCleanupFlat(file, idx, cursorName) {
					return
				}
				// A returned or stored cursor is closed by its new owner.
				if scope, ok := file.FlatParent(idx); ok && propertyMayHoldCallResult(file, idx, callIdx) &&
					resourceHandedOverAfter(file, scope, idx, cursorName) {
					return
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx), fmt.Sprintf("Cursor '%s' from rawQuery/query should be wrapped in use { } or explicitly closed with .close().", cursorName))
			},
		})
	}
	{
		r := &RoomDatabaseVersionNotBumpedRule{BaseRule: BaseRule{RuleName: "RoomDatabaseVersionNotBumped", RuleSetName: "database", Sev: "warning", Desc: "Detects @Database whose version is unchanged while @Entity sources have changed since HEAD. CI-only: skipped unless KRIT_CI_MODE=1."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsParsedFiles, Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
	{
		r := &RoomMultipleWritesMissingTransactionRule{BaseRule: BaseRule{RuleName: "RoomMultipleWritesMissingTransaction", RuleSetName: "database", Sev: "warning", Desc: "Detects Room DAO functions that perform 2+ @Insert/@Update/@Delete calls without being annotated @Transaction."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if hasExactAnnotationFlat(file, idx, "Transaction") {
					return
				}
				body, _ := file.FlatFindChild(idx, "function_body")
				if body == 0 {
					return
				}
				cls, ok := flatEnclosingAncestor(file, idx, "class_declaration", "object_declaration")
				if !ok {
					return
				}
				if !hasExactAnnotationFlat(file, cls, "Dao") {
					return
				}
				writers := daoWriteAnnotatedSiblings(file, cls)
				if len(writers) == 0 {
					return
				}
				count := 0
				wrapped := false
				file.FlatWalkNodes(body, "call_expression", func(callIdx uint32) {
					name := flatCallExpressionName(file, callIdx)
					if name == "" {
						return
					}
					if name == "withTransaction" || name == "runInTransaction" {
						wrapped = true
						return
					}
					if _, ok := writers[name]; ok && roomCallHasLocalReceiver(file, callIdx) {
						count++
					}
				})
				if wrapped || count < 2 {
					return
				}
				fnName := extractIdentifierFlat(file, idx)
				if fnName == "" {
					fnName = "function"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("DAO function '%s' performs multiple @Insert/@Update/@Delete calls but is not @Transaction; wrap it with @Transaction to make the writes atomic.", fnName))
			},
		})
	}
	{
		r := &RoomMigrationUsesExecSQLWithInterpolationRule{BaseRule: BaseRule{RuleName: "RoomMigrationUsesExecSqlWithInterpolation", RuleSetName: "database", Sev: "warning", Desc: "Detects db.execSQL(...) calls inside a Room Migration that use Kotlin string interpolation in the SQL string."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"call_expression"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !flatCallExpressionNameEquals(file, idx, "execSQL") {
					return
				}
				_, args := flatCallExpressionParts(file, idx)
				if args == 0 {
					return
				}
				firstArg := uint32(0)
				for c := file.FlatFirstChild(args); c != 0; c = file.FlatNextSib(c) {
					if file.FlatType(c) == "value_argument" {
						firstArg = c
						break
					}
				}
				expr := flatValueArgumentExpression(file, firstArg)
				if expr == 0 || file.FlatType(expr) != "string_literal" {
					return
				}
				if !flatContainsStringInterpolation(file, expr) || migrationInterpolationsAreConstants(file, expr) {
					return
				}
				if !enclosingMigrationOwnerFlat(file, idx) {
					return
				}
				ctx.EmitAt(callLine(file, idx), callCol(file, idx), "execSQL inside a Room Migration uses string interpolation; use a non-interpolated literal or bindArgs to avoid SQL injection and migration drift.")
			},
		})
	}
	{
		r := &RoomQueryMissingWhereForUpdateRule{BaseRule: BaseRule{RuleName: "RoomQueryMissingWhereForUpdate", RuleSetName: "database", Sev: "warning", Desc: "Detects Room @Query(\"UPDATE ...\")/@Query(\"DELETE ...\") whose SQL text omits a WHERE clause."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				text := findExactAnnotationTextFlat(file, idx, "Query")
				if text == "" {
					return
				}
				sql := roomQueryAnnotationSQL(text)
				if sql == "" {
					return
				}
				keyword, missing := roomQueryMissingWhereSQL(sql)
				if !missing {
					return
				}
				fnName := extractIdentifierFlat(file, idx)
				if roomQueryFunctionNameAllowsFullTable(fnName) {
					return
				}
				if fnName == "" {
					fnName = "function"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("@Query on '%s' issues a %s without a WHERE clause; add a WHERE clause or rename the function to deleteAll/clearAll if a full-table operation is intended.", fnName, keyword))
			},
		})
	}
	{
		r := &RoomSelectStarWithoutLimitRule{BaseRule: BaseRule{RuleName: "RoomSelectStarWithoutLimit", RuleSetName: "database", Sev: "warning", Desc: "Detects Room @Query(\"SELECT * ...\") without a LIMIT clause on a non-Flow/non-PagingSource return type; risks unbounded loads."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				text := findExactAnnotationTextFlat(file, idx, "Query")
				if text == "" {
					return
				}
				sql := roomQueryAnnotationSQL(text)
				if sql == "" {
					return
				}
				if !roomSelectStarMissingLimit(sql) {
					return
				}
				retType := directExplicitTypeTextFlat(file, idx)
				if !roomReturnTypeLoadsCollection(retType) {
					return
				}
				fnName := extractIdentifierFlat(file, idx)
				if fnName == "" {
					fnName = "function"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("@Query on '%s' uses 'SELECT *' without a LIMIT and returns a materialised collection; add a LIMIT or return Flow/PagingSource to avoid unbounded loads.", fnName))
			},
		})
	}
	{
		r := &RoomQueryWithLikeMissingEscapeRule{BaseRule: BaseRule{RuleName: "RoomQueryWithLikeMissingEscape", RuleSetName: "database", Sev: "info", Desc: "Detects Room @Query SQL using LIKE with a bind parameter but no wildcard embedding or ESCAPE directive, suggesting an exact-match instead of a pattern search."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Languages: []scanner.Language{scanner.LangKotlin, scanner.LangJava}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				text := findExactAnnotationTextFlat(file, idx, "Query")
				if text == "" {
					return
				}
				sql := roomQueryAnnotationSQL(text)
				if sql == "" {
					return
				}
				bind, ok := roomQueryLikeBindMissingEscape(sql)
				if !ok {
					return
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("@Query uses 'LIKE :%s' without wildcard embedding or ESCAPE; embed wildcards (e.g. '%%' || :%s || '%%' ESCAPE '\\\\') or rename if exact-match is intended.", bind, bind))
			},
		})
	}
	{
		r := &RoomSuspendQueryInTransactionRule{BaseRule: BaseRule{RuleName: "RoomSuspendQueryInTransaction", RuleSetName: "database", Sev: "warning", Desc: "Detects suspend @Transaction DAO functions whose only DAO call is one sibling suspend @Query method; Room already runs a suspending query in its own transaction, so the outer @Transaction adds nothing."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			NodeTypes: []string{"function_declaration"}, Languages: []scanner.Language{scanner.LangKotlin}, Confidence: r.Confidence(), Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				if !hasExactAnnotationFlat(file, idx, "Transaction") {
					return
				}
				if !file.FlatHasModifier(idx, "suspend") {
					return
				}
				body, _ := file.FlatFindChild(idx, "function_body")
				if body == 0 {
					return
				}
				cls, ok := flatEnclosingAncestor(file, idx, "class_declaration", "object_declaration")
				if !ok {
					return
				}
				if !hasExactAnnotationFlat(file, cls, "Dao") {
					return
				}
				queries := daoSuspendQueryAnnotatedSiblings(file, cls)
				if len(queries) == 0 {
					return
				}
				writes := daoWriteAnnotatedSiblings(file, cls)
				// Several sibling calls need the outer transaction for atomicity; a single query does not.
				siblingCalls := 0
				queryCalls := 0
				file.FlatWalkNodes(body, "call_expression", func(callIdx uint32) {
					name := flatCallExpressionName(file, callIdx)
					if name == "" || !roomCallHasLocalReceiver(file, callIdx) {
						return
					}
					if _, ok := queries[name]; ok {
						siblingCalls++
						queryCalls++
					} else if _, ok := writes[name]; ok {
						siblingCalls++
					}
				})
				if siblingCalls != 1 || queryCalls != 1 {
					return
				}
				fnName := extractIdentifierFlat(file, idx)
				if fnName == "" {
					fnName = "function"
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx),
					fmt.Sprintf("Suspend DAO function '%s' is @Transaction but only calls one suspend @Query method; Room already runs a suspending query in its own transaction, so the outer @Transaction adds nothing. Drop @Transaction or call a second DAO method that needs to be atomic with it.", fnName))
			},
		})
	}
	{
		r := &JdbcPreparedStatementNotClosedRule{BaseRule: BaseRule{RuleName: "JdbcPreparedStatementNotClosed", RuleSetName: "database", Sev: "warning", Desc: "Detects JDBC prepared statements assigned to local properties without .use {} or .close() in the same scope."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev), FIRChecker: true,
			NodeTypes: []string{"property_declaration"}, Confidence: api.ConfidenceMedium, Implementation: r,
			Check: func(ctx *api.Context) {
				idx, file := ctx.Idx, ctx.File
				stmtName := extractIdentifierFlat(file, idx)
				if stmtName == "" {
					return
				}
				callIdx, ok := jdbcPreparedStatementCallFlat(file, idx)
				if !ok {
					return
				}
				if jdbcPreparedStatementHasCleanupFlat(file, idx, stmtName) {
					return
				}
				// A returned, stored, or passed statement is closed by its new owner.
				if scope, ok := file.FlatParent(idx); ok && propertyMayHoldCallResult(file, idx, callIdx) &&
					resourceHandedOverAfter(file, scope, idx, stmtName) {
					return
				}
				ctx.EmitAt(declLine(file, idx), declCol(file, idx), fmt.Sprintf("PreparedStatement '%s' should be wrapped in use { } or explicitly closed with .close().", stmtName))
			},
		})
	}
	{
		r := &RoomFlowQueryWithoutDistinctRule{BaseRule: BaseRule{RuleName: "RoomFlowQueryWithoutDistinct", RuleSetName: "database", Sev: "info", Desc: "Detects callers of Room @Query DAO functions returning Flow<...> that omit a chained .distinctUntilChanged()."}}
		api.Register(&api.Rule{
			ID: r.RuleName, Category: r.RuleSetName, Description: r.Desc, Sev: api.Severity(r.Sev),
			Needs: api.NeedsParsedFiles, Confidence: r.Confidence(), Implementation: r,
			Check: r.check,
		})
	}
}

func init() { registerDatabaseRules() }
