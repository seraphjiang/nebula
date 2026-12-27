// Types of @nebula/testkit/viz. Frame, VizDeclaration and VizType come from @nebula/sdk.
import type { Frame, VizDeclaration, VizType } from "@nebula/sdk";

export interface VizFixture { name: string; frames: Frame[] }
export interface VizCheckResult { check: string; ok: boolean; skipped?: string; errors: string[]; warnings: string[] }
export interface VizConformance { typeId: string; ok: boolean; results: VizCheckResult[]; failed: string[] }
export interface ConformVizOptions {
  declaration: VizDeclaration;
  impl: VizType;
  fixtures: VizFixture[];
  /** The built chunk of this type: its gzip size is checked against budgetGz. */
  bundle?: { file: string } | { bytes: number };
  /** Default 25 KB (ADR 0002 section 10). */
  budgetGz?: number;
  /** Default 1500 ms for mount + update with 200000 rows in happy-dom. */
  perfBudgetMs?: number;
  skip?: string[];
  /** An existing happy-dom Window; default: a new one (needs happy-dom installed). */
  window?: unknown;
}
export const VIZ_CHECKS: string[];
export function loadVizFixtures(dir: string, typeId?: string): VizFixture[];
export function schemaDefaults(schema: unknown): unknown;
export function frameShape(f: Frame): "table" | "timeseries" | "trace";
export function fixtureSatisfies(fx: VizFixture, accepts: NonNullable<VizDeclaration["accepts"]>[number]): boolean;
export function conformViz(typeId: string, opts: ConformVizOptions): Promise<VizConformance>;
export function assertConformViz(typeId: string, opts: ConformVizOptions): Promise<VizConformance>;
export function formatResults(results: VizCheckResult[]): string;
