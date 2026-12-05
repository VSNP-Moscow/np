import PDFDocument from "pdfkit";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const FONT_REGULAR = path.resolve(__dirname, "../../node_modules/dejavu-fonts-ttf/ttf/DejaVuSans.ttf");
const FONT_BOLD = path.resolve(__dirname, "../../node_modules/dejavu-fonts-ttf/ttf/DejaVuSans-Bold.ttf");
const FONT_SERIF = path.resolve(__dirname, "../../node_modules/dejavu-fonts-ttf/ttf/DejaVuSerif.ttf");
const FONT_SERIF_BOLD = path.resolve(__dirname, "../../node_modules/dejavu-fonts-ttf/ttf/DejaVuSerif-Bold.ttf");

const COLORS = {
  ink: "#1B382D",
  pine: "#285843",
  deepPine: "#173C2C",
  body: "#405248",
  muted: "#6E7D73",
  paper: "#FAF8F1",
  white: "#FFFEFA",
  mint: "#E4EFE3",
  amber: "#EEDBA6",
  line: "#D7DFD1",
  softLine: "#E8EDE5",
};

const PAGE = { left: 52, right: 52, top: 48, bottom: 58 };
const CONTENT_WIDTH = 595.28 - PAGE.left - PAGE.right;
const BOTTOM = 842 - PAGE.bottom;

function dateText(value) {
  if (!value) return "Дата не указана";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? String(value) : new Intl.DateTimeFormat("ru-RU", { dateStyle: "long" }).format(date);
}

function valueText(value, fallback = "—") {
  return value === null || value === undefined || value === "" ? fallback : String(value);
}

function addPageIfNeeded(doc, height = 72) {
  if (doc.y + height > BOTTOM) doc.addPage();
}

function textHeight(doc, text, options) {
  return doc.heightOfString(valueText(text), options);
}

function sectionTitle(doc, title, kicker = "") {
  addPageIfNeeded(doc, 48);
  doc.x = PAGE.left;
  if (kicker) {
    doc.font("Bold").fontSize(7).fillColor(COLORS.pine).text(kicker.toUpperCase(), PAGE.left, doc.y, { width: CONTENT_WIDTH, characterSpacing: 0.8 });
    doc.moveDown(0.25);
  }
  doc.font("SerifBold").fontSize(15).fillColor(COLORS.ink).text(title, PAGE.left, doc.y, { width: CONTENT_WIDTH });
  doc.moveDown(0.22);
  doc.strokeColor(COLORS.amber).lineWidth(2).moveTo(PAGE.left, doc.y).lineTo(PAGE.left + 54, doc.y).stroke();
  doc.moveDown(0.65);
}

function drawFooter(doc, pageNumber, pageCount) {
  const y = doc.page.height - 37;
  doc.strokeColor(COLORS.line).lineWidth(0.8).moveTo(PAGE.left, y - 8).lineTo(doc.page.width - PAGE.right, y - 8).stroke();
  doc.font("Regular").fontSize(7.5).fillColor(COLORS.muted).text("НАВИГАТОРПЕДАГОГА · ЦИФРОВОЕ НАСТАВНИЧЕСТВО", PAGE.left, y, { width: 360, lineBreak: false, characterSpacing: 0.35 });
  doc.text(`${pageNumber} / ${pageCount}`, doc.page.width - PAGE.right - 58, y, { width: 58, align: "right", lineBreak: false });
}

function drawFacts(doc, facts) {
  const columns = 2;
  const gap = 18;
  const width = (CONTENT_WIDTH - gap) / columns;
  let rowY = doc.y;
  facts.forEach((fact, index) => {
    const col = index % columns;
    if (col === 0 && index) rowY += 34;
    const x = PAGE.left + col * (width + gap);
    doc.font("Bold").fontSize(7.5).fillColor(COLORS.pine).text(fact.label.toUpperCase(), x, rowY, { width });
    doc.font("Regular").fontSize(9).fillColor(COLORS.body).text(valueText(fact.value), x, rowY + 11, { width, lineGap: 1, ellipsis: true });
  });
  doc.y = rowY + 34;
}

function evidenceRows(doc, rows, emptyText) {
  if (!rows.length) {
    doc.font("Regular").fontSize(9).fillColor(COLORS.muted).text(emptyText, PAGE.left, doc.y, { width: CONTENT_WIDTH });
    doc.moveDown(0.5);
    return;
  }
  rows.forEach((row) => {
    const title = valueText(row.title, "Без названия");
    const description = valueText(row.description, "Подтверждено данными платформы");
    doc.font("SerifBold").fontSize(9.5);
    const titleHeight = textHeight(doc, title, { width: CONTENT_WIDTH - 116, lineGap: 1 });
    doc.font("Regular").fontSize(8.5);
    const descriptionHeight = textHeight(doc, description, { width: CONTENT_WIDTH - 116, lineGap: 2 });
    const height = Math.max(49, 18 + titleHeight + Math.min(descriptionHeight, 48) + 10);
    addPageIfNeeded(doc, height + 8);
    const y = doc.y;
    doc.roundedRect(PAGE.left, y, CONTENT_WIDTH, height, 5).fillAndStroke(COLORS.white, COLORS.softLine);
    doc.rect(PAGE.left, y, 4, height).fill(COLORS.pine);
    doc.font("SerifBold").fontSize(9.5).fillColor(COLORS.ink).text(title, PAGE.left + 16, y + 10, { width: CONTENT_WIDTH - 126, lineGap: 1 });
    doc.font("Regular").fontSize(8.5).fillColor(COLORS.body).text(description, PAGE.left + 16, y + 10 + titleHeight + 3, { width: CONTENT_WIDTH - 126, height: height - titleHeight - 18, lineGap: 2, ellipsis: true });
    doc.font("Regular").fontSize(7.5).fillColor(COLORS.muted).text(dateText(row.date), PAGE.left + CONTENT_WIDTH - 100, y + 11, { width: 84, align: "right", lineBreak: false });
    doc.y = y + height + 8;
  });
}

function drawHeader(doc, profile, generatedAt) {
  const name = valueText(profile.fullName, "Профессиональное портфолио");
  const meta = [profile.subject, profile.school, profile.region].filter(Boolean).map(valueText).join("  ·  ");
  const avatar = profile.avatarBytes && ["image/jpeg", "image/png"].includes(profile.avatarMime) ? Buffer.from(profile.avatarBytes) : null;
  const width = CONTENT_WIDTH - (avatar ? 92 : 0);
  const nameY = 82;
  const subtitle = meta || "Профиль специалиста";
  doc.font("SerifBold").fontSize(27);
  const metaY = nameY + textHeight(doc, name, { width, lineGap: 3 }) + 12;
  doc.font("Regular").fontSize(9.5);
  const detailY = metaY + textHeight(doc, subtitle, { width, lineGap: 2 }) + 12;
  const bottom = Math.max(180, detailY + 28);
  doc.rect(0, 0, doc.page.width, bottom).fill(COLORS.deepPine);
  doc.rect(0, 0, 8, bottom).fill(COLORS.amber);
  doc.font("Bold").fontSize(9).fillColor(COLORS.amber).text("NP  /  НАВИГАТОРПЕДАГОГА", PAGE.left, 42, { width: CONTENT_WIDTH, characterSpacing: 0.9 });
  if (avatar) {
    try { doc.image(avatar, PAGE.left + CONTENT_WIDTH - 72, nameY, { fit: [72, 72], align: "center", valign: "center" }); } catch { /* Leave the document usable if the photo is corrupt. */ }
  }
  doc.font("SerifBold").fontSize(27).fillColor(COLORS.white).text(name, PAGE.left, nameY, { width, lineGap: 3 });
  doc.font("Regular").fontSize(9.5).fillColor(COLORS.mint).text(subtitle, PAGE.left, metaY, { width, lineGap: 2 });
  doc.font("Regular").fontSize(7.5).fillColor(COLORS.mint).text(`Сформировано ${dateText(generatedAt)}   ·   Этап ${valueText(profile.stage, "1")} из 6`, PAGE.left, detailY, { width });
  doc.y = bottom + 24;
}

export function createPortfolioPdf(portfolio) {
  return new Promise((resolve, reject) => {
    const profile = portfolio.profile || {};
    const doc = new PDFDocument({ size: "A4", margins: PAGE, bufferPages: true, info: { Title: `Портфолио ${valueText(profile.fullName)}`, Author: "НавигаторПедагога" } });
    const chunks = [];
    doc.on("data", (chunk) => chunks.push(chunk));
    doc.on("error", reject);
    doc.on("end", () => resolve(Buffer.concat(chunks)));
    doc.registerFont("Regular", FONT_REGULAR);
    doc.registerFont("Bold", FONT_BOLD);
    doc.registerFont("Serif", FONT_SERIF);
    doc.registerFont("SerifBold", FONT_SERIF_BOLD);

    drawHeader(doc, profile, portfolio.generatedAt);

    sectionTitle(doc, "Профессиональный профиль", "01  ·  О специалисте");
    const summary = valueText(portfolio.summary, "Профиль пока формируется.");
    doc.font("Regular").fontSize(10).fillColor(COLORS.body).text(summary, PAGE.left, doc.y, { width: CONTENT_WIDTH, lineGap: 4 });
    doc.moveDown(0.65);
    drawFacts(doc, [
      { label: "Стаж", value: `${valueText(profile.yearsExperience, "0")} лет` },
      { label: "Наставник", value: valueText(profile.mentor, "не назначен") },
      { label: "Сильные стороны", value: (portfolio.strengths || []).join(", ") || "диагностика не завершена" },
      { label: "Точки роста", value: (portfolio.growthAreas || []).join(", ") || "диагностика не завершена" },
    ]);

    sectionTitle(doc, "Профиль компетенций", "02  ·  Диагностика");
    (portfolio.scores || []).forEach((score) => {
      addPageIfNeeded(doc, 29);
      const y = doc.y;
      doc.font("Regular").fontSize(9).fillColor(COLORS.body).text(valueText(score.label), PAGE.left, y, { width: 220 });
      doc.roundedRect(276, y + 2, 218, 8, 4).fill(COLORS.softLine);
      if (score.value) doc.roundedRect(276, y + 2, Math.max(4, 218 * (Number(score.value) / 5)), 8, 4).fill(COLORS.pine);
      doc.font("Bold").fontSize(9).fillColor(COLORS.ink).text(score.value ? `${score.value}/5` : "—", 505, y, { width: 38, align: "right" });
      doc.y = y + 25;
    });

    sectionTitle(doc, "Показатели развития", "03  ·  В динамике");
    const metrics = [
      ["Мероприятий", portfolio.metrics?.completedEvents],
      ["Отчётов", portfolio.metrics?.submittedReports],
      ["Заданий", portfolio.metrics?.completedAssignments],
      ["Материалов", portfolio.metrics?.portfolioItems],
    ];
    addPageIfNeeded(doc, 70);
    const metricsY = doc.y;
    metrics.forEach(([label, value], index) => {
      const x = PAGE.left + index * 123;
      doc.roundedRect(x, metricsY, 111, 54, 5).fill(index === 0 ? COLORS.mint : index === 1 ? COLORS.white : index === 2 ? COLORS.amber : "#EAF1E9").stroke(COLORS.line);
      doc.font("SerifBold").fontSize(17).fillColor(COLORS.ink).text(String(value ?? 0), x + 11, metricsY + 9, { width: 89 });
      doc.font("Bold").fontSize(7).fillColor(COLORS.muted).text(label.toUpperCase(), x + 11, metricsY + 34, { width: 89, characterSpacing: 0.4 });
    });
    doc.y = metricsY + 70;

    sectionTitle(doc, "Подтверждённые достижения", "04  ·  Материалы портфолио");
    evidenceRows(doc, (portfolio.evidence?.items || []).map((item) => ({ title: item.title, description: item.description, date: item.date || item.createdAt })), "Добавленные достижения пока отсутствуют.");

    sectionTitle(doc, "Обучение и мероприятия", "05  ·  Практика");
    evidenceRows(doc, (portfolio.evidence?.events || []).map((item) => ({ title: item.title, description: item.reflection, date: item.completed_at })), "Завершённых мероприятий пока нет.");

    sectionTitle(doc, "Отчёты и рефлексия", "06  ·  Осмысление");
    evidenceRows(doc, (portfolio.evidence?.reports || []).map((item) => ({ title: item.event_title, description: item.report_text, date: item.updated_at })), "Отчётов по дорожной карте пока нет.");

    const range = doc.bufferedPageRange();
    for (let index = range.start; index < range.start + range.count; index += 1) {
      doc.switchToPage(index);
      drawFooter(doc, index + 1, range.count);
    }
    doc.end();
  });
}
