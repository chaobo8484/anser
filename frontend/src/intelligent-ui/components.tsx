import {
  Component,
  type CSSProperties,
  type ErrorInfo,
  type ReactNode,
  useMemo,
  useState,
} from "react";
import { useAuiState } from "@assistant-ui/react";
import { Loader2Icon, TriangleAlertIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import {
  INTELLIGENT_UI_LANGUAGE,
  parseIntelligentUi,
  type IntelligentUiBarChartPoint,
  type IntelligentUiBarChartProps,
  type IntelligentUiCardProps,
  type IntelligentUiCell,
  type IntelligentUiDocument,
  type IntelligentUiNode,
  type IntelligentUiSliderProps,
  type IntelligentUiTableProps,
  type IntelligentUiTextProps,
} from "./schema";
import "./intelligent-ui.css";

const FALLBACK_BAR_COLORS = [
  "var(--accent)",
  "#8b5cf6",
  "#14b8a6",
  "#f59e0b",
  "#ec4899",
  "#22c55e",
];

const NAMED_BAR_COLORS: Record<string, string> = {
  accent: "var(--accent)",
  primary: "var(--accent)",
  blue: "#3b82f6",
  cyan: "#06b6d4",
  teal: "#14b8a6",
  green: "#22c55e",
  success: "#22c55e",
  yellow: "#eab308",
  amber: "#f59e0b",
  orange: "#f97316",
  warning: "#f59e0b",
  red: "#ef4444",
  danger: "#ef4444",
  pink: "#ec4899",
  purple: "#8b5cf6",
  violet: "#8b5cf6",
  muted: "var(--muted)",
};

interface SliderModel {
  id: string;
  min: number;
  max: number;
  step: number;
  precision: number;
  initial: number;
}

function decimalPlaces(value: number): number {
  if (!Number.isFinite(value)) return 0;
  const text = String(value).toLowerCase();
  if (text.includes("e-")) {
    const [base, exponent] = text.split("e-");
    const baseDecimals = base.includes(".") ? base.split(".")[1].length : 0;
    return Math.min(6, baseDecimals + Number(exponent));
  }
  const dot = text.indexOf(".");
  return dot === -1 ? 0 : Math.min(6, text.length - dot - 1);
}

function trimFixed(value: number, precision: number): string {
  const fixed = value.toFixed(Math.max(0, Math.min(4, precision)));
  if (!fixed.includes(".")) return fixed;
  const trimmed = fixed.replace(/\.?0+$/, "");
  return trimmed === "-0" ? "0" : trimmed;
}

function snapSlider(
  raw: number,
  min: number,
  max: number,
  step: number,
): number {
  const clamped = Math.min(max, Math.max(min, raw));
  const maxSteps = Math.floor((max - min) / step + 1e-9);
  const steps = Math.min(
    maxSteps,
    Math.max(0, Math.round((clamped - min) / step)),
  );
  const snapped = Math.min(max, Math.max(min, min + steps * step));
  return Number(snapped.toFixed(6));
}

function makeSliderModel(
  props: IntelligentUiSliderProps,
  id: string,
): SliderModel {
  const min = props.min ?? 0;
  const max = props.max ?? 100;
  const step = props.step ?? 1;
  const precision = props.precision ?? decimalPlaces(step);
  return {
    id,
    min,
    max,
    step,
    precision,
    initial: snapSlider(props.value ?? min, min, max, step),
  };
}

function collectSliders(
  node: IntelligentUiNode,
  path: string,
  out: Map<string, SliderModel>,
): void {
  if (node.type === "Slider") {
    const id = node.props.id ?? `slider-${path}`;
    out.set(id, makeSliderModel(node.props, id));
    return;
  }
  if (node.type === "Card") {
    node.children.forEach((child, index) => {
      collectSliders(child, `${path}.${index}`, out);
    });
  }
}

function buildSliderModels(
  root: IntelligentUiNode,
): Map<string, SliderModel> {
  const out = new Map<string, SliderModel>();
  collectSliders(root, "0", out);
  return out;
}

function resolveText(
  text: string,
  sliders: Map<string, SliderModel>,
  overrides: Record<string, number>,
): string {
  return text.replace(
    /\{\{\s*([A-Za-z][A-Za-z0-9_-]*)\s*\}\}/g,
    (match, id: string) => {
      const model = sliders.get(id);
      if (!model) return match;
      const value = overrides[id] ?? model.initial;
      return trimFixed(value, model.precision);
    },
  );
}

function resolveBarColor(color: string | undefined, index: number): string {
  const raw = color?.trim();
  if (raw) {
    const named = NAMED_BAR_COLORS[raw.toLowerCase()];
    if (named) return named;
    if (/^#(?:[0-9a-f]{3}|[0-9a-f]{4}|[0-9a-f]{6}|[0-9a-f]{8})$/i.test(raw)) {
      return raw;
    }
  }
  return FALLBACK_BAR_COLORS[index % FALLBACK_BAR_COLORS.length];
}

function formatChartValue(value: number): string {
  if (Number.isInteger(value)) return String(value);
  return trimFixed(value, Math.abs(value) >= 100 ? 1 : 2);
}

function renderCell(cell: IntelligentUiCell): ReactNode {
  if (cell === null) return <span className="iui-cell--empty">—</span>;
  if (typeof cell === "boolean") return cell ? "是" : "否";
  return String(cell);
}

function TextView({ props }: { props: IntelligentUiTextProps }) {
  const variant = props.variant ?? "body";
  const className = cn("iui-text", `iui-text--${variant}`);
  switch (variant) {
    case "heading":
      return <h3 className={className}>{props.text}</h3>;
    case "caption":
      return <p className={className}>{props.text}</p>;
    default:
      return <p className={className}>{props.text}</p>;
  }
}

interface NodeViewProps {
  node: IntelligentUiNode;
  path: string;
  sliders: Map<string, SliderModel>;
  overrides: Record<string, number>;
  onSliderChange: (id: string, value: number) => void;
}

function NodeView({
  node,
  path,
  sliders,
  overrides,
  onSliderChange,
}: NodeViewProps) {
  switch (node.type) {
    case "Card": {
      const props: IntelligentUiCardProps = node.props;
      const hasHeader = Boolean(props.title || props.description);
      return (
        <section className="iui-card" data-slot="iui-card">
          {hasHeader ? (
            <header className="iui-card__header">
              {props.title ? (
                <h3 className="iui-card__title">{props.title}</h3>
              ) : null}
              {props.description ? (
                <p className="iui-card__description">{props.description}</p>
              ) : null}
            </header>
          ) : null}
          {node.children.length > 0 ? (
            <div className="iui-card__body">
              {node.children.map((child, index) => (
                <NodeView
                  key={`${path}.${index}`}
                  node={child}
                  path={`${path}.${index}`}
                  sliders={sliders}
                  overrides={overrides}
                  onSliderChange={onSliderChange}
                />
              ))}
            </div>
          ) : null}
        </section>
      );
    }

    case "Text":
      return (
        <TextView
          props={{
            ...node.props,
            text: resolveText(node.props.text, sliders, overrides),
          }}
        />
      );

    case "Slider": {
      const props = node.props;
      const id = props.id ?? `slider-${path}`;
      const model = sliders.get(id) ?? makeSliderModel(props, id);
      const value = overrides[id] ?? model.initial;
      const percent = Math.min(
        100,
        Math.max(
          0,
          ((value - model.min) / Math.max(model.max - model.min, 1e-9)) * 100,
        ),
      );
      const display = trimFixed(value, model.precision);
      return (
        <label className="iui-slider" data-slot="iui-slider">
          <span className="iui-slider__head">
            <span className="iui-slider__label">
              {props.label ?? "调整数值"}
            </span>
            <output className="iui-slider__value">
              {display}
              {props.unit ? (
                <span className="iui-slider__unit">{props.unit}</span>
              ) : null}
            </output>
          </span>
          <input
            className="iui-slider__input"
            type="range"
            min={model.min}
            max={model.max}
            step={model.step}
            value={value}
            aria-label={props.label ?? "滑块"}
            style={
              { "--iui-progress": `${percent}%` } as CSSProperties
            }
            onChange={(event) => {
              const raw = event.currentTarget.valueAsNumber;
              if (!Number.isFinite(raw)) return;
              const next = snapSlider(
                raw,
                model.min,
                model.max,
                model.step,
              );
              onSliderChange(id, next);
            }}
          />
          <span className="iui-slider__scale" aria-hidden="true">
            <span>{trimFixed(model.min, model.precision)}</span>
            <span>{trimFixed(model.max, model.precision)}</span>
          </span>
        </label>
      );
    }

    case "Table": {
      const props: IntelligentUiTableProps = node.props;
      return (
        <figure className="iui-table" data-slot="iui-table">
          {props.caption ? (
            <figcaption className="iui-table__caption">
              {props.caption}
            </figcaption>
          ) : null}
          <div className="iui-table__scroll">
            <table className="iui-table__table">
              <thead>
                <tr>
                  {props.columns.map((column) => (
                    <th
                      key={column.key}
                      scope="col"
                      className={cn(
                        column.align && `iui-align--${column.align}`,
                      )}
                    >
                      {column.label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {props.rows.map((row, rowIndex) => (
                  <tr key={rowIndex}>
                    {props.columns.map((column) => (
                      <td
                        key={column.key}
                        className={cn(
                          column.align && `iui-align--${column.align}`,
                        )}
                      >
                        {renderCell(row[column.key] ?? null)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {props.rows.length === 0 ? (
            <div className="iui-table__empty">暂无数据</div>
          ) : null}
        </figure>
      );
    }

    case "BarChart": {
      const props: IntelligentUiBarChartProps = node.props;
      const data: IntelligentUiBarChartPoint[] = props.data;
      const values = data.map((point) => point.value);
      const dataMin = Math.min(0, ...values);
      const dataMax = Math.max(0, ...values);
      const requestedMax = props.max ?? 0;
      const top = Math.max(requestedMax, dataMax);
      const range = Math.max(top - dataMin, 1e-9);
      const zeroPercent = ((0 - dataMin) / range) * 100;
      const summary = data
        .map((point) => `${point.label} ${formatChartValue(point.value)}`)
        .join("，");
      return (
        <figure className="iui-chart" data-slot="iui-bar-chart">
          {props.title || props.unit ? (
            <figcaption className="iui-chart__header">
              {props.title ? (
                <span className="iui-chart__title">{props.title}</span>
              ) : null}
              {props.unit ? (
                <span className="iui-chart__unit">单位：{props.unit}</span>
              ) : null}
            </figcaption>
          ) : null}
          <div className="iui-chart__scroll">
            <div
              className="iui-chart__grid"
              role="img"
              aria-label={props.title ? `${props.title}：${summary}` : summary}
              style={
                {
                  "--iui-chart-columns": data.length,
                } as CSSProperties
              }
            >
              {data.map((point, index) => {
                const magnitude =
                  point.value === 0
                    ? 0
                    : Math.max(Math.abs(point.value) / range, 0.015) * 100;
                const barStyle: CSSProperties = {
                  height: `${magnitude}%`,
                  background: resolveBarColor(point.color, index),
                  ...(point.value >= 0
                    ? { bottom: `${zeroPercent}%` }
                    : { top: `${100 - zeroPercent}%` }),
                };
                return (
                  <div
                    key={`${point.label}-${index}`}
                    className="iui-chart__column"
                  >
                    <span className="iui-chart__value">
                      {formatChartValue(point.value)}
                    </span>
                    <div className="iui-chart__zone">
                      <span
                        className="iui-chart__zero"
                        style={{ bottom: `${zeroPercent}%` }}
                        aria-hidden="true"
                      />
                      <span
                        className="iui-chart__bar"
                        style={barStyle}
                        title={`${point.label}：${formatChartValue(point.value)}${props.unit ? ` ${props.unit}` : ""}`}
                      />
                    </div>
                    <span className="iui-chart__label" title={point.label}>
                      {point.label}
                    </span>
                  </div>
                );
              })}
            </div>
          </div>
        </figure>
      );
    }

    default:
      return null;
  }
}

function IntelligentUiSurface({
  document,
}: {
  document: IntelligentUiDocument;
}) {
  const sliders = useMemo(
    () => buildSliderModels(document.root),
    [document.root],
  );
  const [overrides, setOverrides] = useState<Record<string, number>>({});

  const handleSliderChange = (id: string, value: number) => {
    setOverrides((previous) =>
      previous[id] === value ? previous : { ...previous, [id]: value },
    );
  };

  return (
    <div
      className="iui-root"
      data-slot="intelligent-ui"
      data-version={document.version}
    >
      <NodeView
        node={document.root}
        path="0"
        sliders={sliders}
        overrides={overrides}
        onSliderChange={handleSliderChange}
      />
    </div>
  );
}

function PendingUi() {
  return (
    <div className="iui-root" role="status" aria-live="polite">
      <div className="iui-pending">
        <Loader2Icon className="iui-pending__icon" aria-hidden="true" />
        <span>正在生成交互界面</span>
        <span className="iui-pending__lines" aria-hidden="true">
          <span />
          <span />
        </span>
      </div>
    </div>
  );
}

function FallbackUi({ code, error }: { code: string; error: string }) {
  return (
    <div className="iui-root">
      <div className="iui-fallback" role="alert">
        <div className="iui-fallback__head">
          <TriangleAlertIcon className="iui-fallback__icon" aria-hidden="true" />
          <span>界面无法渲染</span>
        </div>
        <p className="iui-fallback__error">{error}</p>
        {code.trim() ? (
          <pre className="iui-fallback__code">
            <code>{code}</code>
          </pre>
        ) : null}
      </div>
    </div>
  );
}

interface BoundaryProps {
  code: string;
  children: ReactNode;
}

interface BoundaryState {
  error: Error | null;
}

class IntelligentUiErrorBoundary extends Component<
  BoundaryProps,
  BoundaryState
> {
  state: BoundaryState = { error: null };

  static getDerivedStateFromError(error: unknown): BoundaryState {
    return {
      error: error instanceof Error ? error : new Error(String(error)),
    };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Intelligent UI render failed", error, info);
  }

  componentDidUpdate(previous: BoundaryProps) {
    if (previous.code !== this.props.code && this.state.error) {
      this.setState({ error: null });
    }
  }

  render() {
    if (this.state.error) {
      return (
        <FallbackUi code={this.props.code} error={this.state.error.message} />
      );
    }
    return this.props.children;
  }
}

export function IntelligentUiBlock({ code }: { code: string }) {
  const isRunning = useAuiState(
    (state) => state.message.status?.type === "running",
  );
  const parsed = useMemo(() => parseIntelligentUi(code), [code]);

  if (!parsed.ok) {
    if (isRunning) return <PendingUi />;
    return <FallbackUi code={code} error={parsed.error} />;
  }

  return (
    <IntelligentUiErrorBoundary code={code}>
      <IntelligentUiSurface document={parsed.document} />
    </IntelligentUiErrorBoundary>
  );
}

function NoCodeHeader() {
  return null;
}

export const intelligentUiComponentsByLanguage = {
  [INTELLIGENT_UI_LANGUAGE]: {
    SyntaxHighlighter: IntelligentUiBlock,
    CodeHeader: NoCodeHeader,
  },
};
