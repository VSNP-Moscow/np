<?php
/**
 * mail-relay.php — релей отправки писем для бэкенда «НавигаторПедагога».
 *
 * Причина существования: VPS Timeweb Cloud блокирует исходящий SMTP (анти-спам),
 * а хостинг cn573832.tw1.ru отправляет почту штатно через PHP mail().
 * Node-бэкенд уже умеет этот протокол: sendViaRelay() в email.js шлёт
 * POST {to, subject, text, html, replyTo} с заголовком Authorization: Bearer <secret>.
 *
 * Безопасность: фиксированный секрет (MAIL_RELAY_SECRET ниже), только POST,
 * валидация адресов, лимит длины. Отправитель зашит жёстко.
 */

declare(strict_types=1);

// TODO при деплое: заменить на совпадающее значение с MAIL_RELAY_SECRET в .env VPS
const RELAY_SECRET = 'CHANGE_ME_RELAY_SECRET';
const MAIL_FROM = 'noreply@cn573832.tw1.ru';
const MAIL_FROM_NAME = 'НавигаторПедагога';
const MAX_BODY_BYTES = 262144; // 256 КБ

header('Content-Type: application/json; charset=utf-8');

function fail(int $code, string $message): void {
    http_response_code($code);
    echo json_encode(['error' => $message], JSON_UNESCAPED_UNICODE);
    exit;
}

if (($_SERVER['REQUEST_METHOD'] ?? '') !== 'POST') {
    header('Allow: POST');
    fail(405, 'method not allowed');
}

$auth = $_SERVER['HTTP_AUTHORIZATION'] ?? '';
$secret = '';
if (preg_match('/^Bearer (\S+)$/', $auth, $m)) {
    $secret = $m[1];
} elseif (!empty($_SERVER['HTTP_X_RELAY_SECRET'])) {
    // Фолбэк для хостингов, вырезающих Authorization
    $secret = (string)$_SERVER['HTTP_X_RELAY_SECRET'];
}
if ($secret === '' || !hash_equals(RELAY_SECRET, $secret)) {
    fail(401, 'unauthorized');
}

$raw = file_get_contents('php://input') ?: '';
if (strlen($raw) > MAX_BODY_BYTES) {
    fail(413, 'payload too large');
}
$input = json_decode($raw, true);
if (!is_array($input)) {
    fail(400, 'invalid json');
}

$to = trim((string)($input['to'] ?? ''));
if (!filter_var($to, FILTER_VALIDATE_EMAIL) || preg_match('/[\r\n]/', $to)) {
    fail(400, 'invalid recipient');
}
$subject = mb_substr(trim((string)($input['subject'] ?? '')), 0, 200);
if ($subject === '') {
    fail(400, 'empty subject');
}
$text = (string)($input['text'] ?? '');
$html = (string)($input['html'] ?? '');
if ($text === '' && $html === '') {
    fail(400, 'empty body');
}

$replyTo = trim((string)($input['replyTo'] ?? ''));
$encodedSubject = '=?UTF-8?B?' . base64_encode($subject) . '?=';
$encodedFrom = '=?UTF-8?B?' . base64_encode(MAIL_FROM_NAME) . '?= <' . MAIL_FROM . '>';

$headers = [
    'From: ' . $encodedFrom,
    'MIME-Version: 1.0',
];
if ($html !== '') {
    $headers[] = 'Content-Type: text/html; charset=UTF-8';
    $headers[] = 'Content-Transfer-Encoding: base64';
    $body = base64_encode(chunk_split($html, 76, "\r\n"));
} else {
    $headers[] = 'Content-Type: text/plain; charset=UTF-8';
    $headers[] = 'Content-Transfer-Encoding: base64';
    $body = base64_encode($text);
}
if (filter_var($replyTo, FILTER_VALIDATE_EMAIL)) {
    $headers[] = 'Reply-To: ' . $replyTo;
}

$ok = mail($to, $encodedSubject, $body, implode("\r\n", $headers));
if (!$ok) {
    fail(500, 'mail() failed');
}
echo json_encode(['sent' => true], JSON_UNESCAPED_UNICODE);
