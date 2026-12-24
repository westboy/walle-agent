#!/usr/bin/env python3
"""Render a validated DeckIR to PPTX inside the caller's isolated directory."""

import json
import os
import sys
from pathlib import Path

from pptx import Presentation
from pptx.dml.color import RGBColor
from pptx.enum.shapes import MSO_SHAPE
from pptx.enum.text import MSO_ANCHOR, PP_ALIGN
from pptx.oxml.ns import qn
from pptx.oxml.xmlchemy import OxmlElement
from pptx.util import Inches, Pt


TITLE_LAYOUT = 0
TITLE_CONTENT_LAYOUT = 1
SECTION_LAYOUT = 2
BLANK_LAYOUT = 6

THEMES = {
    "default": {
        "font": "Microsoft YaHei",
        "text": "262626",
        "muted": "666666",
        "background": "FFFFFF",
        "primary": "9E1B22",
        "primary_dark": "6E1117",
        "accent": "C9A227",
        "card": "FFFFFF",
        "line": "E6D9BF",
    },
    "party-history": {
        "font": "Microsoft YaHei",
        "text": "262626",
        "muted": "6B6259",
        "background": "F7F3EA",
        "primary": "9E1B22",
        "primary_dark": "6E1117",
        "accent": "C9A227",
        "card": "FFFFFF",
        "line": "E6D9BF",
    },
}


def rgb(value):
    return RGBColor.from_string(value)


def remove_shape(shape):
    element = shape._element
    element.getparent().remove(element)


def scale_box(slide, box):
    ratio = slide.part.package.presentation_part.presentation.slide_width / Inches(13.333333)
    return (box[0] * ratio, box[1], box[2] * ratio, box[3])


def apply_font(font, name, size, bold=False, color="262626"):
    font.name = name
    font.size = Pt(size)
    font.bold = bold
    font.color.rgb = rgb(color)
    r_pr = font._rPr
    if r_pr is None:
        return
    for tag in ("a:ea", "a:cs"):
        element = r_pr.find(qn(tag))
        if element is None:
            element = OxmlElement(tag)
            r_pr.append(element)
        element.set("typeface", name)


def style_paragraph(paragraph, size, bold=False, align=PP_ALIGN.LEFT, font_name="Microsoft YaHei", color="262626", space_after=6, line_spacing=1.12):
    paragraph.alignment = align
    paragraph.space_after = Pt(space_after)
    paragraph.line_spacing = line_spacing
    apply_font(paragraph.font, font_name, size, bold, color)


def write_plain_text(frame, text, size, bold=False, align=PP_ALIGN.LEFT, font_name="Microsoft YaHei", color="262626", space_after=6, line_spacing=1.12):
    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    for index, line in enumerate(lines):
        paragraph = frame.paragraphs[0] if index == 0 else frame.add_paragraph()
        style_paragraph(paragraph, size, bold, align, font_name, color, space_after, line_spacing)
        paragraph.text = line


def write_runs(frame, runs, size, bold=False, align=PP_ALIGN.LEFT, font_name="Microsoft YaHei", color="262626", space_after=6, line_spacing=1.12):
    paragraph = frame.paragraphs[0]
    style_paragraph(paragraph, size, bold, align, font_name, color, space_after, line_spacing)
    for item in runs:
        lines = item.get("text", "").replace("\r\n", "\n").replace("\r", "\n").split("\n")
        for index, line in enumerate(lines):
            if index:
                paragraph = frame.add_paragraph()
                style_paragraph(paragraph, size, bold, align, font_name, color, space_after, line_spacing)
            run = paragraph.add_run()
            run.text = line
            apply_font(run.font, font_name, size, bool(item.get("bold", bold)), color)
            run.font.italic = bool(item.get("italic", False))
            run.font.underline = bool(item.get("underline", False))


def add_text_box(slide, box, text="", runs=None, size=20, bold=False, align=PP_ALIGN.LEFT, font_name="Microsoft YaHei", color="262626", valign=MSO_ANCHOR.TOP, space_after=6, line_spacing=1.12):
    box = scale_box(slide, box)
    shape = slide.shapes.add_textbox(Inches(box[0]), Inches(box[1]), Inches(box[2]), Inches(box[3]))
    frame = shape.text_frame
    frame.clear()
    frame.word_wrap = True
    frame.vertical_anchor = valign
    frame.margin_left = Inches(0.04)
    frame.margin_right = Inches(0.04)
    frame.margin_top = Inches(0.03)
    frame.margin_bottom = Inches(0.03)
    if runs:
        write_runs(frame, runs, size, bold, align, font_name, color, space_after, line_spacing)
    else:
        write_plain_text(frame, text, size, bold, align, font_name, color, space_after, line_spacing)
    return shape


def set_title(slide, title, blank=False, font_name="Microsoft YaHei", color="262626"):
    if not title:
        return
    title_shape = slide.shapes.title
    if title_shape is not None:
        title_shape.text = title
        for paragraph in title_shape.text_frame.paragraphs:
            style_paragraph(paragraph, 32, True, PP_ALIGN.LEFT, font_name, color, 0, 1.0)
        return
    if blank:
        add_text_box(slide, (0.7, 0.45, 11.9, 0.9), text=title, size=32, bold=True, font_name=font_name, color=color)


def remove_unused_placeholders(slide):
    title_shape = slide.shapes.title
    title_element = title_shape._element if title_shape is not None else None
    for shape in list(slide.shapes):
        if shape.is_placeholder and shape._element is not title_element:
            remove_shape(shape)


def placeholder_box(key, layout):
    if key in ("left", "right"):
        x = 0.7 if key == "left" else 6.85
        return (x, 2.0, 5.8, 4.7)
    if key == "image":
        return (2.65, 1.95, 8.0, 4.85)
    if layout == "title":
        return (1.0, 4.6, 11.3, 2.0)
    return (0.8, 1.95, 11.75, 4.8)


def subtitle_box(layout):
    if layout == "blank":
        return (0.9, 1.4, 11.5, 0.5)
    if layout in ("title_content", "two_column"):
        return (0.9, 1.2, 11.5, 0.6)
    return (0.9, 3.6, 11.5, 0.8)


def add_picture_contained(slide, image_path, box):
    box = scale_box(slide, box)
    left, top, width, height = [Inches(value) for value in box]
    picture = slide.shapes.add_picture(image_path, left, top, width=width)
    scale = min(width / picture.width, height / picture.height)
    picture.width = int(picture.width * scale)
    picture.height = int(picture.height * scale)
    picture.left = int(left + (width - picture.width) / 2)
    picture.top = int(top + (height - picture.height) / 2)


def resolve_asset(input_dir, relative):
    root = (input_dir / "assets").resolve()
    candidate = (input_dir / relative).resolve()
    if os.path.commonpath([str(root), str(candidate)]) != str(root):
        raise ValueError("asset outside staging directory")
    if not candidate.is_file():
        raise ValueError("asset missing")
    return candidate


def set_background(slide, color):
    fill = slide.background.fill
    fill.solid()
    fill.fore_color.rgb = rgb(color)


def add_rect(slide, box, fill_color, line_color=None, rounded=False, line_width=1.0):
    shape_type = MSO_SHAPE.ROUNDED_RECTANGLE if rounded else MSO_SHAPE.RECTANGLE
    shape = slide.shapes.add_shape(shape_type, Inches(box[0]), Inches(box[1]), Inches(box[2]), Inches(box[3]))
    shape.fill.solid()
    shape.fill.fore_color.rgb = rgb(fill_color)
    if line_color:
        shape.line.color.rgb = rgb(line_color)
        shape.line.width = Pt(line_width)
    else:
        shape.line.fill.background()
    return shape


def add_outline_oval(slide, box, line_color, line_width=1.2):
    shape = slide.shapes.add_shape(MSO_SHAPE.OVAL, Inches(box[0]), Inches(box[1]), Inches(box[2]), Inches(box[3]))
    shape.fill.background()
    shape.line.color.rgb = rgb(line_color)
    shape.line.width = Pt(line_width)
    return shape


def add_page_number(slide, number, total, theme, dark=False):
    color = theme["accent"] if dark else theme["muted"]
    add_text_box(
        slide,
        (11.35, 7.08, 1.2, 0.22),
        text=f"{number:02d} / {total:02d}",
        size=9,
        align=PP_ALIGN.RIGHT,
        font_name=theme["font"],
        color=color,
        space_after=0,
        line_spacing=1.0,
    )


def add_placeholder_text(slide, key, value, box, theme, size, color, bold=False, align=PP_ALIGN.LEFT, space_after=6, line_spacing=1.12, input_dir=None, assets=None):
    if value.get("imagePath"):
        add_picture_contained(slide, resolve_asset(input_dir, assets[value["imagePath"]]), box)
        return
    add_text_box(
        slide,
        box,
        text=value.get("text", ""),
        runs=value.get("runs"),
        size=size,
        bold=bold,
        align=align,
        font_name=theme["font"],
        color=color,
        space_after=space_after,
        line_spacing=line_spacing,
    )


def render_party_history_title(presentation, slide_spec, theme, input_dir, assets):
    slide = presentation.slides.add_slide(presentation.slide_layouts[BLANK_LAYOUT])
    set_background(slide, theme["primary_dark"])
    add_rect(slide, (9.45, 0, 3.883333, 7.5), theme["primary"])
    add_rect(slide, (9.28, 0.85, 0.035, 5.8), theme["accent"])
    add_outline_oval(slide, (10.0, 1.05, 2.45, 2.45), theme["accent"], 1.0)
    add_outline_oval(slide, (10.55, 1.6, 1.35, 1.35), theme["accent"], 0.8)
    add_rect(slide, (0.92, 1.22, 0.72, 0.07), theme["accent"])
    add_rect(slide, (0.92, 6.72, 2.1, 0.025), theme["accent"])

    placeholders = slide_spec.get("placeholders", {})
    title = slide_spec.get("title", "")
    subtitle = slide_spec.get("subtitle", "")
    if "title" in placeholders:
        title = placeholders["title"].get("text", "")
    if "subtitle" in placeholders:
        subtitle = placeholders["subtitle"].get("text", "")
    if title:
        add_text_box(slide, (0.92, 2.12, 10.7, 1.45), text=title, size=42, bold=True, font_name=theme["font"], color="FFFFFF", valign=MSO_ANCHOR.MIDDLE, space_after=0, line_spacing=1.0)
    if subtitle:
        add_text_box(slide, (0.96, 3.78, 9.9, 0.72), text=subtitle, size=21, font_name=theme["font"], color=theme["accent"], space_after=0, line_spacing=1.0)
    body = placeholders.get("body", {})
    if body:
        add_placeholder_text(slide, "body", body, (0.96, 4.78, 9.6, 1.25), theme, 15, "F5E9D8", space_after=4, line_spacing=1.15, input_dir=input_dir, assets=assets)
    return slide


def render_party_history_section(presentation, slide_spec, theme, number, total, input_dir, assets):
    slide = presentation.slides.add_slide(presentation.slide_layouts[BLANK_LAYOUT])
    set_background(slide, theme["primary"])
    add_rect(slide, (0, 0, 4.15, 7.5), theme["primary_dark"])
    add_rect(slide, (4.15, 0.75, 0.035, 6.0), theme["accent"])
    add_outline_oval(slide, (0.72, 2.25, 2.7, 2.7), theme["accent"], 1.0)
    add_outline_oval(slide, (1.22, 2.75, 1.7, 1.7), theme["accent"], 0.8)
    add_rect(slide, (0.78, 5.55, 1.0, 0.06), theme["accent"])

    placeholders = slide_spec.get("placeholders", {})
    title = slide_spec.get("title", "")
    subtitle = slide_spec.get("subtitle", "")
    if "title" in placeholders:
        title = placeholders["title"].get("text", "")
    if "subtitle" in placeholders:
        subtitle = placeholders["subtitle"].get("text", "")
    if title:
        add_text_box(slide, (4.85, 2.18, 7.55, 1.35), text=title, size=35, bold=True, font_name=theme["font"], color="FFFFFF", valign=MSO_ANCHOR.MIDDLE, space_after=0, line_spacing=1.0)
    if subtitle:
        add_text_box(slide, (4.9, 3.72, 7.1, 0.78), text=subtitle, size=19, font_name=theme["font"], color=theme["accent"], space_after=0, line_spacing=1.05)
    body = placeholders.get("body", {})
    if body:
        add_placeholder_text(slide, "body", body, (4.9, 4.72, 7.05, 1.35), theme, 15, "F8EDED", space_after=4, line_spacing=1.15, input_dir=input_dir, assets=assets)
    add_page_number(slide, number, total, theme, dark=True)
    return slide


def render_party_history_content(presentation, slide_spec, theme, number, total, input_dir, assets):
    layout_name = slide_spec.get("layout", "blank")
    slide = presentation.slides.add_slide(presentation.slide_layouts[BLANK_LAYOUT])
    set_background(slide, theme["background"])
    add_rect(slide, (0, 0, 13.333333, 0.16), theme["primary"])
    add_rect(slide, (0.76, 0.47, 0.11, 0.64), theme["accent"])

    placeholders = slide_spec.get("placeholders", {})
    title = slide_spec.get("title", "")
    subtitle = slide_spec.get("subtitle", "")
    if "title" in placeholders:
        title = placeholders["title"].get("text", "")
    if "subtitle" in placeholders:
        subtitle = placeholders["subtitle"].get("text", "")
    if title:
        add_text_box(slide, (1.04, 0.4, 11.45, 0.82), text=title, size=29, bold=True, font_name=theme["font"], color=theme["primary_dark"], valign=MSO_ANCHOR.MIDDLE, space_after=0, line_spacing=1.0)
    if subtitle:
        add_text_box(slide, (1.05, 1.2, 11.2, 0.52), text=subtitle, size=14, font_name=theme["font"], color=theme["muted"], space_after=0, line_spacing=1.0)

    if layout_name == "two_column":
        add_rect(slide, (0.76, 1.94, 5.78, 4.78), theme["card"], theme["line"], rounded=True, line_width=0.8)
        add_rect(slide, (6.79, 1.94, 5.78, 4.78), theme["card"], theme["line"], rounded=True, line_width=0.8)
        add_rect(slide, (1.04, 1.94, 1.15, 0.055), theme["accent"])
        add_rect(slide, (7.07, 1.94, 1.15, 0.055), theme["accent"])
        left = placeholders.get("left", {})
        right = placeholders.get("right", {})
        if left:
            add_placeholder_text(slide, "left", left, (1.03, 2.2, 5.24, 4.22), theme, 17, theme["text"], space_after=7, line_spacing=1.16, input_dir=input_dir, assets=assets)
        if right:
            add_placeholder_text(slide, "right", right, (7.06, 2.2, 5.24, 4.22), theme, 17, theme["text"], space_after=7, line_spacing=1.16, input_dir=input_dir, assets=assets)
    else:
        add_rect(slide, (0.76, 1.94, 11.81, 4.78), theme["card"], theme["line"], rounded=True, line_width=0.8)
        add_rect(slide, (1.04, 1.94, 1.15, 0.055), theme["accent"])
        body = placeholders.get("body", {})
        image = placeholders.get("image", {})
        if body and image:
            add_placeholder_text(slide, "body", body, (1.03, 2.2, 6.75, 4.22), theme, 16, theme["text"], space_after=6, line_spacing=1.14, input_dir=input_dir, assets=assets)
            add_placeholder_text(slide, "image", image, (8.05, 2.2, 4.2, 4.22), theme, 16, theme["text"], input_dir=input_dir, assets=assets)
        elif image:
            add_placeholder_text(slide, "image", image, (1.03, 2.2, 11.25, 4.22), theme, 16, theme["text"], input_dir=input_dir, assets=assets)
        elif body:
            add_placeholder_text(slide, "body", body, (1.03, 2.2, 11.25, 4.22), theme, 18, theme["text"], space_after=7, line_spacing=1.16, input_dir=input_dir, assets=assets)

    add_rect(slide, (0.76, 6.98, 11.81, 0.012), theme["line"])
    add_page_number(slide, number, total, theme)
    return slide


def render_slide(presentation, slide_spec, input_dir, assets, theme_name, slide_number, total_slides):
    layout_name = slide_spec.get("layout", "blank")
    theme = THEMES.get(theme_name, THEMES["default"])
    if theme_name == "party-history":
        if layout_name == "title":
            return render_party_history_title(presentation, slide_spec, theme, input_dir, assets)
        if layout_name == "section":
            return render_party_history_section(presentation, slide_spec, theme, slide_number, total_slides, input_dir, assets)
        return render_party_history_content(presentation, slide_spec, theme, slide_number, total_slides, input_dir, assets)

    if layout_name not in ("title", "title_content", "two_column", "section", "blank"):
        raise ValueError("unsupported layout")
    layout_index = {
        "title": TITLE_LAYOUT,
        "title_content": TITLE_CONTENT_LAYOUT,
        "two_column": TITLE_CONTENT_LAYOUT,
        "section": SECTION_LAYOUT,
        "blank": BLANK_LAYOUT,
    }[layout_name]
    slide = presentation.slides.add_slide(presentation.slide_layouts[layout_index])
    placeholders = slide_spec.get("placeholders", {})
    blank = layout_name == "blank"
    if blank and "title" in placeholders:
        add_placeholder(slide, "title", placeholders["title"], layout_name, input_dir, assets, size=32)
    else:
        set_title(slide, slide_spec.get("title", ""), blank, theme["font"], theme["text"])
    remove_unused_placeholders(slide)
    subtitle = placeholders.get("subtitle", {})
    if "subtitle" in placeholders:
        add_placeholder(slide, "subtitle", subtitle, layout_name, input_dir, assets, size=20)
    elif slide_spec.get("subtitle"):
        add_text_box(slide, subtitle_box(layout_name), text=slide_spec["subtitle"], size=20, align=PP_ALIGN.CENTER, font_name=theme["font"], color=theme["muted"])
    for key in sorted(placeholders):
        if blank and key in ("title", "subtitle"):
            continue
        add_placeholder(slide, key, placeholders[key], layout_name, input_dir, assets, size=20, theme=theme)
    return slide


def add_placeholder(slide, key, value, layout, input_dir, assets, size, theme=None):
    theme = theme or THEMES["default"]
    box = subtitle_box(layout) if key == "subtitle" else placeholder_box(key, layout)
    if value.get("imagePath"):
        add_picture_contained(slide, resolve_asset(input_dir, assets[value["imagePath"]]), box)
        return
    add_text_box(
        slide,
        box,
        text=value.get("text", ""),
        runs=value.get("runs"),
        size=size,
        bold=key == "title",
        align=PP_ALIGN.CENTER if key in ("subtitle", "title") else PP_ALIGN.LEFT,
        font_name=theme["font"],
        color=theme["text"] if key != "subtitle" else theme["muted"],
    )


def render(input_path, output_path):
    with open(input_path, "r", encoding="utf-8") as handle:
        payload = json.load(handle)
    deck = payload["deck"]
    if deck.get("schemaVersion") != 1 or deck.get("size") not in ("16:9", "4:3"):
        raise ValueError("unsupported deck")
    presentation = Presentation()
    if deck["size"] == "16:9":
        presentation.slide_width = Inches(13.333333)
        presentation.slide_height = Inches(7.5)
    else:
        presentation.slide_width = Inches(10)
        presentation.slide_height = Inches(7.5)
    input_dir = Path(input_path).resolve().parent
    assets = payload.get("assets", {})
    slides = deck.get("slides", [])
    theme_name = deck.get("theme") or "default"
    for index, slide_spec in enumerate(slides, start=1):
        render_slide(presentation, slide_spec, input_dir, assets, theme_name, index, len(slides))
    presentation.save(output_path)


def main():
    if len(sys.argv) != 3:
        print("PPTX render failed: invalid arguments", file=sys.stderr)
        return 2
    try:
        render(sys.argv[1], sys.argv[2])
    except Exception:
        # The Go boundary classifies failures; never forward user content or host paths.
        print("PPTX render failed", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
