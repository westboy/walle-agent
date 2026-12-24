#!/usr/bin/env python3
"""Render walle DocumentIR with ReportLab; invoked only through PythonRuntime (-I)."""

import json
import math
import os
import posixpath
import sys
from xml.sax.saxutils import escape, quoteattr
from urllib.parse import urlsplit

from reportlab.lib import colors
from reportlab.lib.enums import TA_CENTER, TA_JUSTIFY, TA_LEFT, TA_RIGHT
from reportlab.lib.pagesizes import A4, LETTER, landscape
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import cm
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from reportlab.platypus import (
    BaseDocTemplate,
    Frame,
    Image,
    PageBreak,
    PageTemplate,
    Paragraph,
    Preformatted,
    Spacer,
    Table,
    TableStyle,
)
from reportlab.graphics.shapes import Circle, Drawing, Line, Polygon, Rect, String
from reportlab.platypus.tableofcontents import TableOfContents


FONT = "STSong-Light"
INK = colors.HexColor("#191919")
SECONDARY = colors.HexColor("#666666")
GRID = colors.HexColor("#e7e7e7")
AXIS = colors.HexColor("#c2c2c2")
SURFACE = colors.white
LINK = "#1757ac"
SERIES_COLORS = (
    colors.HexColor("#257de0"),
    colors.HexColor("#f47230"),
    colors.HexColor("#00b894"),
    colors.HexColor("#f2a600"),
    colors.HexColor("#ee7fac"),
    colors.HexColor("#008a17"),
    colors.HexColor("#6a4ce2"),
    colors.HexColor("#ec4647"),
)
ALIGNMENTS = {"left": TA_LEFT, "center": TA_CENTER, "right": TA_RIGHT, "justify": TA_JUSTIFY}


def register_fonts():
    pdfmetrics.registerFont(UnicodeCIDFont(FONT))
    pdfmetrics.registerFontFamily(
        FONT, normal=FONT, bold=FONT, italic=FONT, boldItalic=FONT
    )


def make_styles():
    base = dict(fontName=FONT, wordWrap="CJK", allowWidows=0, allowOrphans=0)
    styles = {
        "body": ParagraphStyle("Body", fontSize=10, leading=16, spaceAfter=6, textColor=INK, **base),
        "heading1": ParagraphStyle("Heading1", fontName=FONT, fontSize=22, leading=28, spaceBefore=4, spaceAfter=10, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "heading2": ParagraphStyle("Heading2", fontName=FONT, fontSize=16, leading=21, spaceBefore=10, spaceAfter=7, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "heading3": ParagraphStyle("Heading3", fontName=FONT, fontSize=13, leading=18, spaceBefore=8, spaceAfter=5, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "heading4": ParagraphStyle("Heading4", fontName=FONT, fontSize=11, leading=15, spaceBefore=7, spaceAfter=4, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "heading5": ParagraphStyle("Heading5", fontName=FONT, fontSize=10, leading=14, spaceBefore=6, spaceAfter=3, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "heading6": ParagraphStyle("Heading6", fontName=FONT, fontSize=9, leading=13, spaceBefore=5, spaceAfter=3, keepWithNext=True, textColor=INK, wordWrap="CJK"),
        "subtitle": ParagraphStyle("Subtitle", fontSize=12, leading=18, spaceAfter=10, textColor=SECONDARY, alignment=TA_CENTER, **base),
        "caption": ParagraphStyle("Caption", fontSize=8.5, leading=12, spaceBefore=3, spaceAfter=7, textColor=SECONDARY, alignment=TA_CENTER, **base),
        "callout": ParagraphStyle("Callout", fontSize=10, leading=15, spaceBefore=4, spaceAfter=8, borderPadding=8, backColor=colors.HexColor("#f9f9f9"), borderColor=GRID, borderWidth=0.5, textColor=INK, **base),
        "quote": ParagraphStyle("Quote", fontSize=10, leading=15, leftIndent=12, rightIndent=8, spaceBefore=4, spaceAfter=8, borderPadding=8, backColor=colors.HexColor("#f9f9f9"), borderColor=AXIS, borderWidth=0.5, textColor=SECONDARY, **base),
        "list": ParagraphStyle("List", fontSize=10, leading=15, spaceAfter=3, leftIndent=16, bulletIndent=2, bulletFontName=FONT, bulletFontSize=10, textColor=INK, **base),
        "table": ParagraphStyle("TableText", fontSize=8.5, leading=12, spaceAfter=0, textColor=INK, **base),
        "table_header": ParagraphStyle("TableHeader", fontName=FONT, fontSize=8.5, leading=12, spaceAfter=0, textColor=INK, wordWrap="CJK"),
        "code": ParagraphStyle("Code", fontName=FONT, fontSize=8.5, leading=12, backColor=colors.HexColor("#f9f9f9"), borderPadding=8, spaceBefore=4, spaceAfter=8, textColor=INK),
        "toc_title": ParagraphStyle("TOCTitle", fontName=FONT, fontSize=18, leading=24, spaceAfter=12, textColor=INK, wordWrap="CJK"),
        "chart_title": ParagraphStyle("ChartTitle", fontName=FONT, fontSize=10, leading=14, spaceBefore=4, spaceAfter=5, keepWithNext=True, textColor=INK, wordWrap="CJK"),
    }
    for level in range(6):
        styles["toc%d" % level] = ParagraphStyle(
            "TOC%d" % level,
            fontName=FONT,
            fontSize=10,
            leading=14,
            leftIndent=level * 14,
            firstLineIndent=0,
            spaceBefore=2,
            textColor=INK,
            wordWrap="CJK",
        )
    return styles


def safe_link(value):
    if not isinstance(value, str) or not value or value != value.strip():
        return ""
    if any(char.isspace() or ord(char) < 32 for char in value):
        return ""
    try:
        parsed = urlsplit(value)
    except ValueError:
        return ""
    scheme = parsed.scheme.lower()
    if scheme in ("http", "https") and parsed.netloc:
        return value
    if scheme == "mailto" and parsed.path and not parsed.netloc:
        return value
    return ""


def safe_color(value):
    if isinstance(value, str) and len(value) == 7 and value.startswith("#"):
        try:
            int(value[1:], 16)
            return value
        except ValueError:
            pass
    return ""


def inline_markup(text, runs):
    if not runs:
        return escape("" if text is None else str(text))
    fragments = []
    for run in runs:
        if not isinstance(run, dict):
            continue
        content = escape(str(run.get("text", "")))
        if run.get("bold"):
            content = "<b>%s</b>" % content
        if run.get("italic"):
            content = "<i>%s</i>" % content
        if run.get("underline"):
            content = "<u>%s</u>" % content
        if run.get("strike"):
            content = "<strike>%s</strike>" % content
        if run.get("code"):
            content = '<font name="%s" backColor="#f1f5f9">%s</font>' % (FONT, content)
        color = safe_color(run.get("color", ""))
        if color:
            content = '<font color="%s">%s</font>' % (color, content)
        link = safe_link(run.get("link", ""))
        if link:
            content = '<link href=%s color="%s"><u>%s</u></link>' % (quoteattr(link), LINK, content)
        fragments.append(content)
    return "".join(fragments)


def aligned_style(style, align):
    if align not in ALIGNMENTS:
        return style
    return ParagraphStyle("Aligned", parent=style, alignment=ALIGNMENTS[align])


def text_paragraph(text, runs, style, align="", bullet=None):
    return Paragraph(inline_markup(text, runs), aligned_style(style, align), bulletText=bullet)


class HeadingParagraph(Paragraph):
    def __init__(self, text, runs, style, level, bookmark):
        super().__init__(inline_markup(text, runs), style)
        self.plain_text = "" if text is None else str(text)
        if runs:
            self.plain_text = "".join(str(run.get("text", "")) for run in runs if isinstance(run, dict))
        self.heading_level = level
        self.bookmark = bookmark


class ReportLabDocumentTemplate(BaseDocTemplate):
    def afterFlowable(self, flowable):
        if not isinstance(flowable, HeadingParagraph):
            return
        self.canv.bookmarkPage(flowable.bookmark)
        self.notify(
            "TOCEntry",
            (
                flowable.heading_level - 1,
                escape(flowable.plain_text),
                self.page,
                flowable.bookmark,
            ),
        )


def page_spec(document):
    page = document.get("page") or {}
    size = A4 if page.get("size", "A4") != "Letter" else LETTER
    if page.get("orientation", "portrait") == "landscape":
        size = landscape(size)
    margins = page.get("marginsCm") or {}
    values = []
    for key, default in (("top", 2.54), ("bottom", 2.54), ("left", 3.18), ("right", 3.18)):
        try:
            value = float(margins.get(key, default))
        except (TypeError, ValueError):
            value = default
        values.append(max(0.5, min(10.0, value)) * cm)
    return page, size, values


def header_footer(canvas, doc, page, styles):
    canvas.saveState()
    canvas.setFont(FONT, 8)
    canvas.setFillColor(SECONDARY)
    header = str(page.get("header", "")).replace("\r", " ").replace("\n", " ")
    footer = str(page.get("footer", "")).replace("\r", " ").replace("\n", " ")
    if header:
        canvas.drawString(doc.leftMargin, doc.pagesize[1] - max(0.35 * cm, doc.topMargin * 0.45), header)
    if footer:
        canvas.drawString(doc.leftMargin, max(0.25 * cm, doc.bottomMargin * 0.4), footer)
    if page.get("pageNumbers"):
        canvas.drawRightString(doc.pagesize[0] - doc.rightMargin, max(0.25 * cm, doc.bottomMargin * 0.4), str(doc.page))
    canvas.restoreState()


def new_toc(styles):
    toc = TableOfContents()
    toc.levelStyles = [styles["toc%d" % level] for level in range(6)]
    toc.dotsMinLevel = 0
    return toc


def list_flowables(block, styles):
    ordered = bool(block.get("ordered"))
    counters = {}
    result = []
    for item in block.get("items", []):
        if not isinstance(item, dict):
            continue
        level = int(item.get("level", block.get("level", 0)) or 0)
        level = max(0, min(2, level))
        for deeper in list(counters):
            if deeper > level:
                del counters[deeper]
        counters[level] = counters.get(level, 0) + 1
        bullet = "%d." % counters[level] if ordered else "•"
        style = ParagraphStyle(
            "ListItem",
            parent=styles["list"],
            leftIndent=16 + level * 14,
            bulletIndent=2 + level * 14,
        )
        result.append(text_paragraph(item.get("text", ""), item.get("runs", []), style, bullet=bullet))
    return result


def table_flowable(header, rows, weights, doc, styles):
    header = header or [" "]
    column_count = len(header)

    def cell(value, bold=False, align=""):
        if isinstance(value, dict):
            text = value.get("text", "")
            bold = bool(value.get("bold", bold))
            align = value.get("align", align)
        else:
            text = value
        style = styles["table_header"] if bold else styles["table"]
        return text_paragraph(text, [], aligned_style(style, align))

    data = [[cell(value, bold=True) for value in header]]
    for row in rows:
        values = list(row)
        if len(values) < column_count:
            values.extend([""] * (column_count - len(values)))
        data.append([cell(value) for value in values[:column_count]])

    widths = []
    try:
        candidate = [float(value) for value in (weights or [])]
    except (TypeError, ValueError):
        candidate = []
    if len(candidate) != column_count or any(not math.isfinite(value) or value <= 0 for value in candidate):
        candidate = [1.0] * column_count
    # 先按最大值归一化再求和，避免多个极大有限权重累加溢出为 Inf。
    peak = max(candidate)
    scaled = [value / peak for value in candidate]
    total = sum(scaled)
    widths = [max(8.0, float(doc.width) * (value / total)) for value in scaled]
    table = Table(data, colWidths=widths, repeatRows=1, hAlign="LEFT")
    commands = [
        ("BACKGROUND", (0, 0), (-1, 0), colors.HexColor("#efefef")),
        ("TEXTCOLOR", (0, 0), (-1, -1), INK),
        ("GRID", (0, 0), (-1, -1), 0.4, AXIS),
        ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("LEFTPADDING", (0, 0), (-1, -1), 4),
        ("RIGHTPADDING", (0, 0), (-1, -1), 4),
        ("TOPPADDING", (0, 0), (-1, -1), 4),
        ("BOTTOMPADDING", (0, 0), (-1, -1), 4),
    ]
    for row_index in range(2, len(data), 2):
        commands.append(("BACKGROUND", (0, row_index), (-1, row_index), colors.HexColor("#f9f9f9")))
    table.setStyle(TableStyle(commands))
    return table


def image_flowables(block, assets, doc, styles):
    image_key = posixpath.normpath(str(block.get("path", "")).strip())
    asset_path = assets.get(image_key)
    if not asset_path or not os.path.isfile(asset_path):
        raise ValueError("image asset missing")
    image = Image(asset_path)
    natural_width = float(image.imageWidth)
    natural_height = float(image.imageHeight)
    if natural_width <= 0 or natural_height <= 0:
        raise ValueError("image dimensions invalid")
    width = float(block.get("widthCm", 0) or 0) * cm
    if width <= 0:
        width = natural_width
    width = min(width, float(doc.width))
    height = natural_height * width / natural_width
    if height > float(doc.height):
        height = float(doc.height)
        width = natural_width * height / natural_height
    image.drawWidth = width
    image.drawHeight = height
    image.hAlign = "CENTER"
    result = [image]
    caption = block.get("caption", "")
    if caption:
        result.append(text_paragraph(caption, [], styles["caption"]))
    return result


def format_number(value):
    try:
        number = float(value)
    except (TypeError, ValueError):
        return "0"
    if not math.isfinite(number):
        return "0"
    if abs(number) >= 1_000_000:
        return "%.3gM" % (number / 1_000_000)
    if abs(number) >= 10_000:
        return "%.3gK" % (number / 1_000)
    if abs(number) >= 100 or number == int(number):
        return "%.0f" % number
    return "%.3g" % number


def chart_values(chart, series_index):
    values = chart.get("series", [])[series_index].get("values", [])
    result = []
    for value in values:
        try:
            number = float(value)
        except (TypeError, ValueError):
            number = 0.0
        result.append(number if math.isfinite(number) else 0.0)
    return result


def chart_axes(drawing, chart, width, height):
    left, right, top, bottom = 48, 16, 34, 34
    plot_width = max(20.0, width - left - right)
    plot_height = max(20.0, height - top - bottom)
    values = [value for index in range(len(chart.get("series", []))) for value in chart_values(chart, index)]
    low = min([0.0] + values)
    high = max([0.0] + values)
    if low == high:
        high = 1.0 if high == 0 else high * 1.1
        low -= abs(low) * 0.1
    padding = (high - low) * 0.06
    low -= padding
    high += padding
    span = high - low
    if not math.isfinite(span) or span <= 0:
        raise ValueError("chart range is not finite")

    def y(value):
        # 先除后乘：先把数值归一化到 [0,1]，再乘像素尺寸，
        # 避免巨大有限值在乘法阶段溢出为 Inf。
        normalized = (value - low) / span
        if not math.isfinite(normalized):
            raise ValueError("chart coordinate is not finite")
        return bottom + normalized * plot_height

    for index in range(5):
        value = low + span * (index / 4.0)
        line_y = y(value)
        drawing.add(Line(left, line_y, left + plot_width, line_y, strokeColor=GRID, strokeWidth=0.5))
        drawing.add(String(left - 5, line_y - 2, format_number(value), fontName=FONT, fontSize=6.5, fillColor=SECONDARY, textAnchor="end"))
    drawing.add(Line(left, bottom, left + plot_width, bottom, strokeColor=AXIS, strokeWidth=0.7))
    categories = chart.get("categories", [])
    step = max(1, int(math.ceil(len(categories) / 12.0)))
    for index in range(len(categories)):
        if index % step and index != len(categories) - 1:
            continue
        x = left + (index + 0.5) * plot_width / max(1, len(categories))
        label = "C%d" % (index + 1)
        drawing.add(String(x, bottom - 11, label, fontName=FONT, fontSize=6.5, fillColor=SECONDARY, textAnchor="middle"))
    return left, top, plot_width, plot_height, low, high, y


def chart_legend(drawing, chart, width, height):
    count = len(chart.get("series", []))
    if count < 2:
        return
    item_width = (width - 20) / count
    for index in range(count):
        x = 10 + index * item_width
        drawing.add(Rect(x, height - 13, 8, 8, fillColor=SERIES_COLORS[index], strokeColor=None))
        drawing.add(String(x + 12, height - 12, "S%d" % (index + 1), fontName=FONT, fontSize=7, fillColor=SECONDARY))


def bar_chart(chart, width, height):
    drawing = Drawing(width, height)
    left, top, plot_width, plot_height, low, high, y = chart_axes(drawing, chart, width, height)
    categories = chart.get("categories", [])
    series = chart.get("series", [])
    if not categories or not series:
        return drawing
    band = plot_width / len(categories)
    gap = min(2.0, max(0.25, band * 0.03))
    bar_width = max(0.5, min(18.0, (band - 2 - gap * (len(series) - 1)) / len(series)))
    zero_y = y(0.0)
    all_values = [value for series_index in range(len(series)) for value in chart_values(chart, series_index)]
    maximum = max(all_values)
    minimum = min(all_values)
    labeled = set()
    for series_index in range(len(series)):
        for category_index, value in enumerate(chart_values(chart, series_index)):
            if value == maximum or minimum < 0 and value == minimum:
                labeled.add((series_index, category_index))
    for category_index in range(len(categories)):
        group_width = len(series) * bar_width + (len(series) - 1) * gap
        start = left + category_index * band + (band - group_width) / 2
        for series_index in range(len(series)):
            value = chart_values(chart, series_index)[category_index]
            value_y = y(value)
            x = start + series_index * (bar_width + gap)
            y0, y1 = min(value_y, zero_y), max(value_y, zero_y)
            drawing.add(Rect(x, y0, bar_width, max(0.8, y1 - y0), fillColor=SERIES_COLORS[series_index], strokeColor=None))
            if (series_index, category_index) in labeled:
                label_y = value_y + 3 if value >= 0 else value_y - 8
                drawing.add(String(x + bar_width / 2, label_y, format_number(value), fontName=FONT, fontSize=6.5, fillColor=INK, textAnchor="middle"))
    chart_legend(drawing, chart, width, height)
    return drawing


def line_chart(chart, width, height):
    drawing = Drawing(width, height)
    left, top, plot_width, plot_height, low, high, y = chart_axes(drawing, chart, width, height)
    categories = chart.get("categories", [])
    series = chart.get("series", [])
    if not categories or not series:
        return drawing
    for series_index in range(len(series)):
        points = []
        for category_index, value in enumerate(chart_values(chart, series_index)):
            x = left + category_index * plot_width / max(1, len(categories) - 1) if len(categories) > 1 else left + plot_width / 2
            points.append((x, y(value)))
        for index in range(1, len(points)):
            drawing.add(Line(points[index - 1][0], points[index - 1][1], points[index][0], points[index][1], strokeColor=SERIES_COLORS[series_index], strokeWidth=1.5))
        for x, point_y in points:
            drawing.add(Circle(x, point_y, 4, fillColor=SURFACE, strokeColor=None))
            drawing.add(Circle(x, point_y, 2.8, fillColor=SERIES_COLORS[series_index], strokeColor=None))
    chart_legend(drawing, chart, width, height)
    return drawing


def pie_chart(chart, width, height):
    drawing = Drawing(width, height)
    categories = chart.get("categories", [])
    if not categories or not chart.get("series"):
        return drawing
    values = [max(0.0, value) for value in chart_values(chart, 0)]
    peak = max(values) if values else 0.0
    if not math.isfinite(peak) or peak <= 0:
        scaled = []
    else:
        # 先按最大值归一化再做聚合与求和，避免巨大有限值累加溢出为 Inf。
        scaled = [value / peak for value in values]
    aggregate = len(scaled) > 8
    if aggregate:
        scaled = scaled[:7] + [sum(scaled[7:])]
    total = sum(scaled)
    center_x, center_y = width / 2, height / 2
    radius = min(width * 0.36, height * 0.38)
    if total <= 0:
        drawing.add(Circle(center_x, center_y, radius, fillColor=colors.HexColor("#efefef"), strokeColor=AXIS, strokeWidth=0.5))
        return drawing
    angle = -math.pi / 2
    for index, value in enumerate(scaled):
        if value <= 0:
            continue
        extent = 2 * math.pi * value / total
        color = SECONDARY if aggregate and index == 7 else SERIES_COLORS[index]
        steps = max(3, int(extent * 24))
        points = [(center_x, center_y)]
        for step in range(steps + 1):
            current = angle + extent * step / steps
            points.append((center_x + radius * math.cos(current), center_y + radius * math.sin(current)))
        drawing.add(Polygon(points, fillColor=color, strokeColor=SURFACE, strokeWidth=1.2))
        if extent >= 0.16:
            middle = angle + extent / 2
            label = "C%d" % (index + 1) if not aggregate or index < 7 else "C8+"
            drawing.add(String(center_x + radius * 0.68 * math.cos(middle), center_y + radius * 0.68 * math.sin(middle) - 2, label, fontName=FONT, fontSize=7, fillColor=INK, textAnchor="middle"))
        angle += extent
    return drawing


def chart_data_table(chart, doc, styles):
    series = chart.get("series", [])
    header = ["编号", "分类"]
    for index, item in enumerate(series):
        header.append("S%d · %s" % (index + 1, item.get("name", "")))
    rows = []
    for category_index, category in enumerate(chart.get("categories", [])):
        row = [{"text": "C%d" % (category_index + 1)}, {"text": category}]
        for series_index in range(len(series)):
            values = chart_values(chart, series_index)
            value = values[category_index] if category_index < len(values) else 0.0
            row.append({"text": format_number(value), "align": "right"})
        rows.append(row)
    return table_flowable(header, rows, [], doc, styles)


def chart_flowables(block, doc, styles):
    chart = block.get("chart") or {}
    width = max(40.0, min(500.0, float(doc.width)))
    height = 250.0
    kind = chart.get("kind")
    if kind == "bar":
        drawing = bar_chart(chart, width, height)
    elif kind == "line":
        drawing = line_chart(chart, width, height)
    elif kind == "pie":
        drawing = pie_chart(chart, width, height)
    else:
        raise ValueError("unsupported chart")
    result = []
    title = chart.get("title", "")
    if title:
        result.append(text_paragraph(title, [], styles["chart_title"]))
    result.append(drawing)
    caption = block.get("caption", "")
    if caption:
        result.append(text_paragraph(caption, [], styles["caption"]))
    result.append(Spacer(1, 5))
    result.append(chart_data_table(chart, doc, styles))
    result.append(Spacer(1, 8))
    return result


def build_story(document, assets, doc, styles):
    story = []
    page = document.get("page") or {}
    if page.get("toc"):
        story.append(text_paragraph("目录", [], styles["toc_title"]))
        story.append(new_toc(styles))
        story.append(PageBreak())
    heading_count = 0
    for block in document.get("blocks", []):
        if not isinstance(block, dict):
            continue
        kind = block.get("type")
        text = block.get("text", "")
        runs = block.get("runs", [])
        align = block.get("align", "")
        if kind == "heading":
            level = max(1, min(6, int(block.get("level", 1) or 1)))
            heading_count += 1
            story.append(HeadingParagraph(text, runs, styles["heading%d" % level], level, "heading-%d" % heading_count))
        elif kind == "paragraph":
            style_name = block.get("style", "normal")
            style = styles.get(style_name, styles["body"])
            story.append(text_paragraph(text, runs, style, align))
        elif kind == "quote":
            story.append(text_paragraph(text, runs, styles["quote"], align))
        elif kind == "code":
            # Preformatted 按纯文本逐行绘制，不解析 XML，因此代码中的尖括号保持字面量。
            story.append(Preformatted(str(text), styles["code"]))
        elif kind == "list":
            story.extend(list_flowables(block, styles))
        elif kind == "table":
            story.append(table_flowable(block.get("header", []), block.get("rows", []), block.get("widths", []), doc, styles))
            story.append(Spacer(1, 8))
        elif kind == "image":
            story.extend(image_flowables(block, assets, doc, styles))
            story.append(Spacer(1, 6))
        elif kind == "chart":
            story.extend(chart_flowables(block, doc, styles))
        elif kind == "page_break":
            story.append(PageBreak())
        elif kind == "toc":
            story.append(text_paragraph("目录", [], styles["toc_title"]))
            story.append(new_toc(styles))
            story.append(PageBreak())
    return story


def render(input_path, output_path):
    with open(input_path, "r", encoding="utf-8") as handle:
        payload = json.load(handle)
    document = payload.get("document") or {}
    assets = payload.get("assets") or {}
    register_fonts()
    styles = make_styles()
    page, page_size, margins = page_spec(document)
    top, bottom, left, right = margins
    doc = ReportLabDocumentTemplate(
        output_path,
        pagesize=page_size,
        leftMargin=left,
        rightMargin=right,
        topMargin=top,
        bottomMargin=bottom,
        pageCompression=1,
    )
    frame = Frame(doc.leftMargin, doc.bottomMargin, doc.width, doc.height, id="main", leftPadding=0, rightPadding=0, topPadding=0, bottomPadding=0)
    doc.addPageTemplates(PageTemplate(id="main", frames=[frame], onPage=lambda canvas, current: header_footer(canvas, current, page, styles)))
    meta = document.get("meta") or {}
    doc.title = str(meta.get("title", ""))
    doc.author = str(meta.get("author", ""))
    doc.subject = str(meta.get("subject", ""))
    if meta.get("keywords"):
        doc.keywords = ", ".join(str(value) for value in meta["keywords"])
    doc.multiBuild(build_story(document, assets, doc, styles))


def main():
    if len(sys.argv) != 3:
        raise SystemExit(2)
    render(sys.argv[1], sys.argv[2])


if __name__ == "__main__":
    try:
        main()
    except Exception:
        # 调用方只公开固定错误类别，避免宿主路径或素材细节进入 stderr。
        raise SystemExit(1)
