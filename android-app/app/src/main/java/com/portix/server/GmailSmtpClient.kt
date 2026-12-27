package com.portix.server

import android.util.Base64
import java.io.BufferedReader
import java.io.BufferedWriter
import java.io.InputStreamReader
import java.io.OutputStreamWriter
import java.net.InetSocketAddress
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/**
 * Lightweight zero-dependency SMTPS client (smtp.gmail.com:465) using a Google App Password.
 * Never logs credentials.
 */
object GmailSmtpClient {
    data class MailResult(val ok: Boolean, val message: String)

    fun send(
        senderEmail: String,
        appPassword: String,
        recipientEmail: String,
        subject: String,
        body: String
    ): MailResult {
        val from = senderEmail.trim()
        val to = recipientEmail.trim().ifEmpty { from }
        val pass = appPassword.replace("\\s+".toRegex(), "")

        if (from.isEmpty() || pass.isEmpty()) {
            return MailResult(false, "Gmail address and App Password are required.")
        }
        if (!from.contains("@") || !to.contains("@")) {
            return MailResult(false, "Invalid email address.")
        }

        val cleanSubject = subject.replace("\r", " ").replace("\n", " ")
        val factory = SSLSocketFactory.getDefault() as SSLSocketFactory
        val rawSocket = factory.createSocket() as SSLSocket
        return try {
            rawSocket.use { sock ->
                sock.soTimeout = 15_000
                sock.connect(InetSocketAddress("smtp.gmail.com", 465), 10_000)
                sock.startHandshake()

                val reader = BufferedReader(InputStreamReader(sock.inputStream, Charsets.UTF_8))
                val writer = BufferedWriter(OutputStreamWriter(sock.outputStream, Charsets.UTF_8))

                fun readResp(): Pair<Int, String> {
                    val sb = StringBuilder()
                    var code = 0
                    while (true) {
                        val line = reader.readLine() ?: break
                        sb.append(line).append('\n')
                        if (line.length >= 4 && line[0].isDigit() && line[1].isDigit() && line[2].isDigit()) {
                            code = line.substring(0, 3).toIntOrNull() ?: 0
                            if (line[3] == ' ') break
                        }
                    }
                    return code to sb.toString().trim()
                }

                fun sendCmd(cmd: String) {
                    writer.write(cmd)
                    writer.write("\r\n")
                    writer.flush()
                }

                val (greetCode, greetMsg) = readResp()
                if (greetCode != 220) return MailResult(false, "SMTP greeting failed: $greetMsg")

                sendCmd("EHLO portix.local")
                val (ehloCode, ehloMsg) = readResp()
                if (ehloCode != 250) return MailResult(false, "EHLO failed: $ehloMsg")

                sendCmd("AUTH LOGIN")
                val (authCode, authMsg) = readResp()
                if (authCode != 334) return MailResult(false, "AUTH LOGIN rejected: $authMsg")

                sendCmd(Base64.encodeToString(from.toByteArray(Charsets.UTF_8), Base64.NO_WRAP))
                val (uCode, uMsg) = readResp()
                if (uCode != 334) return MailResult(false, "Username rejected: $uMsg")

                sendCmd(Base64.encodeToString(pass.toByteArray(Charsets.UTF_8), Base64.NO_WRAP))
                val (pCode, pMsg) = readResp()
                if (pCode != 235) return MailResult(false, "Authentication failed (check App Password): $pCode")

                sendCmd("MAIL FROM:<$from>")
                val (mfCode, mfMsg) = readResp()
                if (mfCode != 250) return MailResult(false, "MAIL FROM rejected: $mfMsg")

                sendCmd("RCPT TO:<$to>")
                val (rcCode, rcMsg) = readResp()
                if (rcCode != 250 && rcCode != 251) return MailResult(false, "RCPT TO rejected: $rcMsg")

                sendCmd("DATA")
                val (dCode, dMsg) = readResp()
                if (dCode != 354) return MailResult(false, "DATA rejected: $dMsg")

                val dateHdr = SimpleDateFormat("EEE, dd MMM yyyy HH:mm:ss Z", Locale.US).format(Date())
                val safeBody = body.replace("\r\n", "\n").split("\n").joinToString("\r\n") { line ->
                    if (line.startsWith(".")) ".$line" else line
                }

                writer.write("From: Portix Server <$from>\r\n")
                writer.write("To: <$to>\r\n")
                writer.write("Subject: $cleanSubject\r\n")
                writer.write("Date: $dateHdr\r\n")
                writer.write("MIME-Version: 1.0\r\n")
                writer.write("Content-Type: text/plain; charset=UTF-8\r\n")
                writer.write("\r\n")
                writer.write(safeBody)
                writer.write("\r\n.\r\n")
                writer.flush()

                val (okCode, okMsg) = readResp()
                if (okCode != 250) return MailResult(false, "Send failed: $okMsg")

                runCatching {
                    sendCmd("QUIT")
                    readResp()
                }
                MailResult(true, "Email sent to $to")
            }
        } catch (e: Exception) {
            MailResult(false, "SMTP error: ${e.message ?: "connection failed"}")
        }
    }
}
