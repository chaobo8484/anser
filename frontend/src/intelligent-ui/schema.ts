/**
 * Intelligent UI — Phase 0/1 schema.
 *
 * A fenced ```intelligent-ui block contains a JSON tree:
 *
 * {
 *   "version": 1,
 *   "root": {
 *     "type": "Card",
 *     "props": { "title": "Example" },
 *     "children": [
 *       { "type": "Text", "props": { "text": "Hello" } },
 *       { "type": "Slider", "props": { "id": "n", "label": "Count", "min": 1, "max": 10, "value": 3 } },
 *       { "type": "Text", "props": { "text": "Current: {{n}}" } }
 *     ]
 *   }
 * }
 *
 * Phase 1 only renders a fixed component catalog. No model-authored
 * JavaScript, HTML or arbitrary React components are executed.
 */

export const INTELLIGENT_UI_LANGUAGE = "intelligent-ui";

export const INTELLIGENT_UI_TYPES = [
  "Card",
  "Text",
  "Slider",
  "Table",
  "BarChart",
] as const;

export type IntelligentUiType = (typeof INTELLIGENT_UI_TYPES)[number];

export type IntelligentUiTextVariant = "body" | "heading" | "muted" | "caption";

export interface IntelligentUiTextProps {
  text: string;
  variant?: IntelligentUiTextVariant;
}

export interface IntelligentUiCardProps {
  title?: string;
  description?: string;
}

export interface IntelligentUiSliderProps {
  id?: string;
  label?: string;
  unit?: string;
  min?: number;
  max?: number;
  step?: number;
  value?: number;
  precision?: number;
}

export type IntelligentUiAlign = "left" | "center" | "right";

export interface IntelligentUiTableColumn {
  key: string;
  label: string;
  align?: IntelligentUiAlign;
}

export type IntelligentUiCell = string | number | boolean | null;

export interface IntelligentUiTableProps {
  columns: IntelligentUiTableColumn[];
  rows: Array<Record<string, IntelligentUiCell>>;
  caption?: string;
}

export interface IntelligentUiBarChartPoint {
  label: string;
  value: number;
  color?: string;
}

export interface IntelligentUiBarChartProps {
  title?: string;
  unit?: string;
  max?: number;
  data: IntelligentUiBarChartPoint[];
}

export type IntelligentUiNode =
  | {
      type: "Card";
      props: IntelligentUiCardProps;
      children: IntelligentUiNode[];
    }
  | { type: "Text"; props: IntelligentUiTextProps }
  | { type: "Slider"; props: IntelligentUiSliderProps }
  | { type: "Table"; props: IntelligentUiTableProps }
  | { type: "BarChart"; props: IntelligentUiBarChartProps };

export interface IntelligentUiDocument {
  version: number;
  root: IntelligentUiNode;
}

export type IntelligentUiParseResult =
  | { ok: true; document: IntelligentUiDocument }
  | { ok: false; error: string };

const MAX_SOURCE_LENGTH = 200_000;
const MAX_NODES = 200;
const MAX_DEPTH = 12;
const MAX_CHILDREN = 60;
const MAX_TABLE_ROWS = 200;
const MAX_CHART_POINTS = 80;
const MAX_CELLS = 4_000;
const SLIDER_ID_PATTERN = /^[A-Za-z][A-Za-z0-9_-]{0,39}$/;

class ValidationError extends Error {}

function fail(message: string): never {
  throw new ValidationError(message);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isFiniteNumber(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function checkOptionalString(
  props: Record<string, unknown>,
  key: string,
  component: string,
  maxLength = 4_000,
): void {
  const value = props[key];
  if (value === undefined) return;
  if (typeof value !== "string") {
    fail(`${component}.${key} 必须是字符串`);
  }
  if (value.length > maxLength) {
    fail(`${component}.${key} 过长（最多 ${maxLength} 个字符）`);
  }
}

function checkOptionalNumber(
  props: Record<string, unknown>,
  key: string,
  component: string,
): void {
  if (props[key] !== undefined && !isFiniteNumber(props[key])) {
    fail(`${component}.${key} 必须是数字`);
  }
}

interface ValidateContext {
  nodes: number;
  cells: number;
  sliderIds: Set<string>;
}

function validateChildren(
  raw: unknown,
  ctx: ValidateContext,
  depth: number,
  parent: string,
): IntelligentUiNode[] {
  if (raw === undefined) return [];
  if (!Array.isArray(raw)) fail(`${parent}.children 必须是数组`);
  if (raw.length > MAX_CHILDREN) {
    fail(`${parent} 的子组件过多（最多 ${MAX_CHILDREN} 个）`);
  }
  return raw.map((child, index) =>
    validateNode(child, ctx, depth + 1, `${parent}[${index}]`),
  );
}

function validateCard(
  props: Record<string, unknown>,
  raw: Record<string, unknown>,
  ctx: ValidateContext,
  depth: number,
  path: string,
): IntelligentUiNode {
  checkOptionalString(props, "title", "Card", 200);
  checkOptionalString(props, "description", "Card", 1_000);
  return {
    type: "Card",
    props: {
      ...(typeof props.title === "string" ? { title: props.title } : {}),
      ...(typeof props.description === "string"
        ? { description: props.description }
        : {}),
    },
    children: validateChildren(raw.children, ctx, depth, path),
  };
}

function validateText(props: Record<string, unknown>): IntelligentUiNode {
  if (typeof props.text !== "string") fail("Text.text 必须是字符串");
  if (props.text.length > 20_000) fail("Text.text 过长（最多 20000 个字符）");
  if (
    props.variant !== undefined &&
    !["body", "heading", "muted", "caption"].includes(String(props.variant))
  ) {
    fail("Text.variant 只能是 body / heading / muted / caption");
  }
  return {
    type: "Text",
    props: {
      text: props.text,
      ...(props.variant !== undefined
        ? { variant: props.variant as IntelligentUiTextVariant }
        : {}),
    },
  };
}

function validateSlider(
  props: Record<string, unknown>,
  ctx: ValidateContext,
): IntelligentUiNode {
  checkOptionalString(props, "id", "Slider", 40);
  checkOptionalString(props, "label", "Slider", 120);
  checkOptionalString(props, "unit", "Slider", 24);
  for (const key of ["min", "max", "step", "value", "precision"] as const) {
    checkOptionalNumber(props, key, "Slider");
  }

  const id = props.id;
  if (id !== undefined) {
    if (typeof id !== "string" || !SLIDER_ID_PATTERN.test(id)) {
      fail("Slider.id 必须以字母开头，只能包含字母、数字、_ 或 -，最多 40 个字符");
    }
    if (ctx.sliderIds.has(id)) {
      fail(`Slider.id 重复：${id}`);
    }
    ctx.sliderIds.add(id);
  }

  const min = props.min === undefined ? 0 : (props.min as number);
  const max = props.max === undefined ? 100 : (props.max as number);
  if (max <= min) fail("Slider.max 必须大于 Slider.min");

  const step = props.step === undefined ? 1 : (props.step as number);
  if (step <= 0) fail("Slider.step 必须大于 0");
  if (step > max - min) fail("Slider.step 不能大于 Slider.max - Slider.min");

  if (props.precision !== undefined) {
    const precision = props.precision as number;
    if (!Number.isInteger(precision) || precision < 0 || precision > 4) {
      fail("Slider.precision 必须是 0 到 4 之间的整数");
    }
  }

  return {
    type: "Slider",
    props: {
      ...(typeof props.id === "string" ? { id: props.id } : {}),
      ...(typeof props.label === "string" ? { label: props.label } : {}),
      ...(typeof props.unit === "string" ? { unit: props.unit } : {}),
      ...(props.min !== undefined ? { min } : {}),
      ...(props.max !== undefined ? { max } : {}),
      ...(props.step !== undefined ? { step } : {}),
      ...(props.value !== undefined ? { value: props.value as number } : {}),
      ...(props.precision !== undefined
        ? { precision: props.precision as number }
        : {}),
    },
  };
}

function normalizeCell(
  cell: unknown,
  rowIndex: number,
  columnKey: string,
  ctx: ValidateContext,
): IntelligentUiCell {
  ctx.cells += 1;
  if (ctx.cells > MAX_CELLS) {
    fail(`Table 单元格总数过多（最多 ${MAX_CELLS} 个）`);
  }
  if (
    cell === null ||
    cell === undefined ||
    typeof cell === "string" ||
    typeof cell === "number" ||
    typeof cell === "boolean"
  ) {
    if (typeof cell === "string" && cell.length > 2_000) {
      fail(`Table.rows[${rowIndex}].${columnKey} 单元格文本过长`);
    }
    return cell ?? null;
  }
  fail(`Table.rows[${rowIndex}].${columnKey} 的单元格只能是文本、数字、布尔值或 null`);
}

function validateTable(
  props: Record<string, unknown>,
  ctx: ValidateContext,
): IntelligentUiNode {
  checkOptionalString(props, "caption", "Table", 200);
  const columns = props.columns;
  if (!Array.isArray(columns) || columns.length === 0) {
    fail("Table.columns 必须是非空数组");
  }
  if (columns.length > 20) fail("Table 列数过多（最多 20 列）");

  const seenKeys = new Set<string>();
  const normalizedColumns = columns.map((column, index) => {
    if (typeof column === "string") {
      if (!column) fail(`Table.columns[${index}] 不能为空字符串`);
      if (seenKeys.has(column)) fail(`Table.columns key 重复：${column}`);
      seenKeys.add(column);
      return { key: column, label: column };
    }
    if (!isRecord(column)) fail(`Table.columns[${index}] 必须是字符串或对象`);
    const key = column.key;
    const label = column.label;
    if (typeof key !== "string" || key === "") {
      fail(`Table.columns[${index}].key 必须是非空字符串`);
    }
    if (key.length > 80) fail(`Table.columns[${index}].key 过长`);
    if (seenKeys.has(key)) fail(`Table.columns key 重复：${key}`);
    seenKeys.add(key);
    if (label !== undefined && typeof label !== "string") {
      fail(`Table.columns[${index}].label 必须是字符串`);
    }
    if (label !== undefined && label.length > 80) {
      fail(`Table.columns[${index}].label 过长`);
    }
    if (
      column.align !== undefined &&
      !["left", "center", "right"].includes(String(column.align))
    ) {
      fail(`Table.columns[${index}].align 只能是 left / center / right`);
    }
    return {
      key,
      label: typeof label === "string" ? label : key,
      ...(column.align !== undefined
        ? { align: column.align as IntelligentUiAlign }
        : {}),
    };
  });

  const rows = props.rows;
  if (!Array.isArray(rows)) fail("Table.rows 必须是数组");
  if (rows.length > MAX_TABLE_ROWS) {
    fail(`Table 行数过多（最多 ${MAX_TABLE_ROWS} 行）`);
  }
  const normalizedRows = rows.map((row, index) => {
    const out: Record<string, IntelligentUiCell> = {};
    if (Array.isArray(row)) {
      if (row.length > normalizedColumns.length + 4) {
        fail(`Table.rows[${index}] 单元格过多`);
      }
      normalizedColumns.forEach((column, columnIndex) => {
        out[column.key] = normalizeCell(
          row[columnIndex],
          index,
          column.key,
          ctx,
        );
      });
      return out;
    }
    if (!isRecord(row)) {
      fail(`Table.rows[${index}] 必须是数组或对象`);
    }
    normalizedColumns.forEach((column) => {
      out[column.key] = normalizeCell(
        row[column.key],
        index,
        column.key,
        ctx,
      );
    });
    return out;
  });

  return {
    type: "Table",
    props: {
      columns: normalizedColumns,
      rows: normalizedRows,
      ...(typeof props.caption === "string" ? { caption: props.caption } : {}),
    },
  };
}

function validateBarChart(props: Record<string, unknown>): IntelligentUiNode {
  checkOptionalString(props, "title", "BarChart", 200);
  checkOptionalString(props, "unit", "BarChart", 24);
  checkOptionalNumber(props, "max", "BarChart");
  if (props.max !== undefined && (props.max as number) <= 0) {
    fail("BarChart.max 必须大于 0");
  }

  const data = props.data;
  if (!Array.isArray(data) || data.length === 0) {
    fail("BarChart.data 必须是非空数组");
  }
  if (data.length > MAX_CHART_POINTS) {
    fail(`BarChart 数据点过多（最多 ${MAX_CHART_POINTS} 个）`);
  }
  const normalizedData = data.map((point, index) => {
    if (!isRecord(point)) fail(`BarChart.data[${index}] 必须是对象`);
    if (typeof point.label !== "string") {
      fail(`BarChart.data[${index}].label 必须是字符串`);
    }
    if (point.label.length > 80) fail(`BarChart.data[${index}].label 过长`);
    if (!isFiniteNumber(point.value)) {
      fail(`BarChart.data[${index}].value 必须是数字`);
    }
    if (
      point.color !== undefined &&
      (typeof point.color !== "string" || point.color.length > 32)
    ) {
      fail(`BarChart.data[${index}].color 必须是短字符串`);
    }
    return {
      label: point.label,
      value: point.value,
      ...(typeof point.color === "string" ? { color: point.color } : {}),
    };
  });

  return {
    type: "BarChart",
    props: {
      data: normalizedData,
      ...(typeof props.title === "string" ? { title: props.title } : {}),
      ...(typeof props.unit === "string" ? { unit: props.unit } : {}),
      ...(props.max !== undefined ? { max: props.max as number } : {}),
    },
  };
}

function validateNode(
  raw: unknown,
  ctx: ValidateContext,
  depth: number,
  path: string,
): IntelligentUiNode {
  if (!isRecord(raw)) fail(`${path} 必须是对象`);
  if (depth > MAX_DEPTH) fail("界面嵌套层级过深");
  ctx.nodes += 1;
  if (ctx.nodes > MAX_NODES) fail(`界面组件过多（最多 ${MAX_NODES} 个）`);

  const type = raw.type;
  if (
    typeof type !== "string" ||
    !(INTELLIGENT_UI_TYPES as readonly string[]).includes(type)
  ) {
    fail(`${path}.type 不是支持的组件：${String(type)}`);
  }

  const props = raw.props === undefined ? {} : raw.props;
  if (!isRecord(props)) fail(`${path}.props 必须是对象`);

  switch (type as IntelligentUiType) {
    case "Card":
      return validateCard(props, raw, ctx, depth, path);
    case "Text":
      return validateText(props);
    case "Slider":
      return validateSlider(props, ctx);
    case "Table":
      return validateTable(props, ctx);
    case "BarChart":
      return validateBarChart(props);
  }
}

export function parseIntelligentUi(source: string): IntelligentUiParseResult {
  const text = source.trim();
  if (!text) return { ok: false, error: "界面内容为空" };
  if (text.length > MAX_SOURCE_LENGTH) {
    return { ok: false, error: "界面内容过长" };
  }

  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (error) {
    return {
      ok: false,
      error: error instanceof Error ? error.message : "JSON 解析失败",
    };
  }

  try {
    if (!isRecord(raw)) fail("界面根数据必须是对象");
    const version =
      typeof raw.version === "number" && Number.isFinite(raw.version)
        ? raw.version
        : 1;
    if (version !== 1) fail(`不支持的界面版本：${version}`);
    const rootRaw = "root" in raw ? raw.root : raw;
    const root = validateNode(
      rootRaw,
      { nodes: 0, cells: 0, sliderIds: new Set<string>() },
      0,
      "root",
    );
    return { ok: true, document: { version, root } };
  } catch (error) {
    return {
      ok: false,
      error: error instanceof Error ? error.message : "界面数据无效",
    };
  }
}
