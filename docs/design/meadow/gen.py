import html

ICONS = {
 "archive":"M20.54 5.23l-1.39-1.68C18.88 3.21 18.47 3 18 3H6c-.47 0-.88.21-1.16.55L3.46 5.23C3.17 5.57 3 6.02 3 6.5V19c0 1.1.9 2 2 2h14c1.1 0 2-.9 2-2V6.5c0-.48-.17-.93-.46-1.27zM12 17.5L6.5 12H10v-2h4v2h3.5L12 17.5zM5.12 5l.81-1h12l.94 1H5.12z",
 "delete":"M6 19c0 1.1.9 2 2 2h8c1.1 0 2-.9 2-2V7H6v12zM19 4h-3.5l-1-1h-5l-1 1H5v2h14V4z",
 "spam":"M15.73 3H8.27L3 8.27v7.46L8.27 21h7.46L21 15.73V8.27L15.73 3zM12 17.3c-.72 0-1.3-.58-1.3-1.3 0-.72.58-1.3 1.3-1.3.72 0 1.3.58 1.3 1.3 0 .72-.58 1.3-1.3 1.3zm1-4.3h-2V7h2v6z",
 "mail":"M20 4H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V6c0-1.1-.9-2-2-2zm0 4l-8 5-8-5V6l8 5 8-5v2z",
 "mailOpen":"M21.99 8c0-.72-.37-1.35-.94-1.7L12 1 2.95 6.3C2.38 6.65 2 7.28 2 8v10c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2l-.01-10zM12 13L3.74 7.84 12 3l8.26 4.84L12 13z",
 "move":"M20 6h-8l-2-2H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V8c0-1.1-.9-2-2-2zm-8 11v-3H8v-2h4V9l4 4-4 4z",
 "star":"M12 17.27L18.18 21l-1.64-7.03L22 9.24l-7.19-.61L12 2 9.19 8.63 2 9.24l5.46 4.73L5.82 21z",
 "starOutline":"M22 9.24l-7.19-.62L12 2 9.19 8.63 2 9.24l5.46 4.73L5.82 21 12 17.27 18.18 21l-1.63-7.03L22 9.24zM12 15.4l-3.76 2.27 1-4.28-3.32-2.88 4.38-.38L12 6.1l1.71 4.04 4.38.38-3.32 2.88 1 4.28L12 15.4z",
 "refresh":"M17.65 6.35C16.2 4.9 14.21 4 12 4c-4.42 0-7.99 3.58-7.99 8s3.57 8 7.99 8c3.73 0 6.84-2.55 7.73-6h-2.08c-.82 2.33-3.04 4-5.65 4-3.31 0-6-2.69-6-6s2.69-6 6-6c1.66 0 3.14.69 4.22 1.78L13 11h7V4l-2.35 2.35z",
 "close":"M19 6.41L17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z",
 "attach":"M16.5 6v11.5c0 2.21-1.79 4-4 4s-4-1.79-4-4V5c0-1.38 1.12-2.5 2.5-2.5s2.5 1.12 2.5 2.5v10.5c0 .55-.45 1-1 1s-1-.45-1-1V6H10v9.5c0 1.38 1.12 2.5 2.5 2.5s2.5-1.12 2.5-2.5V5c0-2.21-1.79-4-4-4S7 2.79 7 5v12.5c0 3.04 2.46 5.5 5.5 5.5s5.5-2.46 5.5-5.5V6h-1.5z",
 "menu":"M3 18h18v-2H3v2zm0-5h18v-2H3v2zm0-7v2h18V6H3z",
 "search":"M15.5 14h-.79l-.28-.27C15.41 12.59 16 11.11 16 9.5 16 5.91 13.09 3 9.5 3S3 5.91 3 9.5 5.91 16 9.5 16c1.61 0 3.09-.59 4.23-1.57l.27.28v.79l5 4.99L20.49 19l-4.99-5zm-6 0C7.01 14 5 11.99 5 9.5S7.01 5 9.5 5 14 7.01 14 9.5 11.99 14 9.5 14z",
 "caret":"M7 10l5 5 5-5z",
 "help":"M11 18h2v-2h-2v2zm1-16C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm0 18c-4.41 0-8-3.59-8-8s3.59-8 8-8 8 3.59 8 8-3.59 8-8 8zm0-14c-2.21 0-4 1.79-4 4h2c0-1.1.9-2 2-2s2 .9 2 2c0 2-3 1.75-3 5h2c0-2.25 3-2.5 3-5 0-2.21-1.79-4-4-4z",
 "settings":"M19.14 12.94c.04-.3.06-.61.06-.94 0-.32-.02-.64-.07-.94l2.03-1.58c.18-.14.23-.41.12-.61l-1.92-3.32c-.12-.22-.37-.29-.59-.22l-2.39.96c-.5-.38-1.03-.7-1.62-.94l-.36-2.54c-.04-.24-.24-.41-.48-.41h-3.84c-.24 0-.43.17-.47.41l-.36 2.54c-.59.24-1.13.57-1.62.94l-2.39-.96c-.22-.08-.47 0-.59.22L2.74 8.87c-.12.21-.08.47.12.61l2.03 1.58c-.05.3-.09.63-.09.94s.02.64.07.94l-2.03 1.58c-.18.14-.23.41-.12.61l1.92 3.32c.12.22.37.29.59.22l2.39-.96c.5.38 1.03.7 1.62.94l.36 2.54c.05.24.24.41.48.41h3.84c.24 0 .44-.17.47-.41l.36-2.54c.59-.24 1.13-.56 1.62-.94l2.39.96c.22.08.47 0 .59-.22l1.92-3.32c.12-.22.07-.47-.12-.61l-2.01-1.58zM12 15.6c-1.98 0-3.6-1.62-3.6-3.6s1.62-3.6 3.6-3.6 3.6 1.62 3.6 3.6-1.62 3.6-3.6 3.6z",
 "inbox":"M19 3H4.99c-1.11 0-1.98.89-1.98 2L3 19c0 1.1.88 2 1.99 2H19c1.1 0 2-.9 2-2V5c0-1.11-.9-2-2-2zm0 12h-4c0 1.66-1.35 3-3 3s-3-1.34-3-3H4.99V5H19v10z",
 "send":"M2.01 21L23 12 2.01 3 2 10l15 2-15 2z",
 "draft":"M21.99 8c0-.72-.37-1.35-.94-1.7L12 1 2.95 6.3C2.38 6.65 2 7.28 2 8v10c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2l-.01-10zM12 13L3.74 7.84 12 3l8.26 4.84L12 13z",
 "allMail":"M20 4H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V6c0-1.1-.9-2-2-2zm0 14H4V8l8 5 8-5v10zm-8-7L4 6h16l-8 5z",
 "edit":"M3 17.25V21h3.75L17.81 9.94l-3.75-3.75L3 17.25zM20.71 7.04c.39-.39.39-1.02 0-1.41l-2.34-2.34c-.39-.39-1.02-.39-1.41 0l-1.83 1.83 3.75 3.75 1.83-1.83z",
 "back":"M20 11H7.83l5.59-5.59L12 4l-8 8 8 8 1.41-1.41L7.83 13H20v-2z",
 "reply":"M10 9V5l-7 7 7 7v-4.1c5 0 8.5 1.6 11 5.1-1-5-4-10-11-11z",
 "replyAll":"M7 8V5l-7 7 7 7v-3l-4-4 4-4zm6 1V5l-7 7 7 7v-4.1c5 0 8.5 1.6 11 5.1-1-5-4-10-11-11z",
 "forward":"M12 8V4l8 8-8 8v-4H4V8z",
 "chevL":"M15.41 7.41L14 6l-6 6 6 6 1.41-1.41L10.83 12z",
 "chevR":"M10 6L8.59 7.41 13.17 12l-4.58 4.59L10 18l6-6z",

 "bullets":"M4 10.5c-.83 0-1.5.67-1.5 1.5s.67 1.5 1.5 1.5 1.5-.67 1.5-1.5-.67-1.5-1.5-1.5zm0-6c-.83 0-1.5.67-1.5 1.5S3.17 7.5 4 7.5 5.5 6.83 5.5 6 4.83 4.5 4 4.5zm0 12c-.83 0-1.5.68-1.5 1.5s.68 1.5 1.5 1.5 1.5-.68 1.5-1.5-.67-1.5-1.5-1.5zM7 19h14v-2H7v2zm0-6h14v-2H7v2zm0-8v2h14V5H7z",
 "numbered":"M2 17h2v.5H3v1h1v.5H2v1h3v-4H2v1zm1-9h1V4H2v1h1v3zm-1 3h1.8L2 13.1v.9h3v-1H3.2L5 10.9V10H2v1zm5-6v2h14V5H7zm0 14h14v-2H7v2zm0-6h14v-2H7v2z",
 "quote":"M6 17h3l2-4V7H5v6h3zm8 0h3l2-4V7h-6v6h3z",
 "indent":"M3 21h18v-2H3v2zM3 8v8l4-4-4-4zm8 9h10v-2H11v2zM3 3v2h18V3H3zm8 6h10V7H11v2zm0 4h10v-2H11v2z",
 "outdent":"M11 17h10v-2H11v2zm-8-5l4 4V8l-4 4zm0 9h18v-2H3v2zM3 3v2h18V3H3zm8 6h10V7H11v2zm0 4h10v-2H11v2z",
 "link":"M3.9 12c0-1.71 1.39-3.1 3.1-3.1h4V7H7c-2.76 0-5 2.24-5 5s2.24 5 5 5h4v-1.9H7c-1.71 0-3.1-1.39-3.1-3.1zM8 13h8v-2H8v2zm9-6h-4v1.9h4c1.71 0 3.1 1.39 3.1 3.1s-1.39 3.1-3.1 3.1h-4V17h4c2.76 0 5-2.24 5-5s-2.24-5-5-5z",
 "clear":"M3.27 5L2 6.27l6.97 6.97L6.5 19h3l1.57-3.66L16.73 21 18 19.73 3.27 5zM6 5v.18L8.82 8h2.4l-.72 1.68 2.1 2.1L14.21 8H20V5H6z",
 "minimize":"M6 19h12v2H6z",
 "expand":"M7 14H5v5h5v-2H7v-3zm-2-4h2V7h3V5H5v5zm12 7h-3v2h5v-5h-2v3zM14 5v2h3v3h2V5h-5z",
 "popout":"M19 19H5V5h7V3H5c-1.11 0-2 .9-2 2v14c0 1.1.89 2 2 2h14c1.1 0 2-.9 2-2v-7h-2v7zM14 3v2h3.59l-9.83 9.83 1.41 1.41L19 6.41V10h2V3h-7z",
 "pdf":"M20 2H8c-1.1 0-2 .9-2 2v12c0 1.1.9 2 2 2h12c1.1 0 2-.9 2-2V4c0-1.1-.9-2-2-2zM4 6H2v14c0 1.1.9 2 2 2h14v-2H4V6z",
}
def ico(n, size=20):
    return f'<svg class="icon" width="{size}" height="{size}" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><use href="#i-{n}"/></svg>'
SPRITE = '<svg width="0" height="0" style="position:absolute" aria-hidden="true"><defs>' + "".join(f'<symbol id="i-{k}" viewBox="0 0 24 24"><path d="{v}"/></symbol>' for k,v in ICONS.items()) + '</defs></svg>'

ROWS = [
 # who, count, subject, snippet, time, unread, starred, attach, chip, avatar(initials, tone), state
 ("Ann Lee",3,"Quarterly planning notes","Hi all, attaching the draft for Thursday. Could you each add your headcount before then","10:14 PM",1,1,0,"Projects","AL",1,""),
 ("Priya Shah",0,"Your invoice is ready","Invoice 2026-1142 for December is attached. Payment is due within 30 days","3:14 PM",0,0,1,"","PS",2,""),
 ("GitHub",0,"[velo] PR #214 merged","relistan merged 3 commits into main: Restyle the web UI and size message frames","8:14 AM",1,0,0,"","GH",3,"sel"),
 ("Marcus Webb",3,"Lunch on Thursday?","I can do 12:30 if the Dockside place works for you, otherwise the noodle bar","1:14 AM",1,0,0,"","MW",4,"sel"),
 ("Stripe",0,"Security alert for your account","A new sign-in to your dashboard was detected from Dublin, Ireland","Dec 16",0,0,0,"Projects","S",5,""),
 ("Dana Ortiz",0,"Re: Design review follow-ups","Thanks for the notes. I moved the toolbar question to the top of the doc","Dec 16",1,1,0,"","DO",1,"hover"),
 ("Linear",3,"Weekly digest","12 issues closed, 4 opened, and 3 moved into the next cycle on Velo","Dec 16",1,0,1,"","L",3,""),
 ("Sam Okafor",0,"Flight confirmation: SFO to DUB","Your booking is confirmed. Check-in opens 24 hours before departure","Dec 15",0,0,1,"","SO",2,""),
 ("Figma",0,"Welcome aboard","You now have edit access to Velo UI kit. Here are three files to start with","Dec 15",1,0,0,"Projects","F",4,""),
 ("Rosa Kim",2,"Draft: release checklist","Pasting my current list below, please add anything I have missed on the mail side","Dec 15",0,0,0,"","RK",5,""),
]

def row(r):
    who,count,subj,snip,time,unread,starred,attach,chip,av,tone,state = r
    cls = "row" + (" row--unread" if unread else "") + (" row--selected" if state=="sel" else "") + (" row--hover" if state=="hover" else "")
    chk = " checked" if state=="sel" else ""
    star = ico("star" if starred else "starOutline")
    chips = f'<span class="row__folders"><span class="row__folder">{chip}</span></span>' if chip else ""
    att = f'<span class="row__attachment">{ico("attach",16)}</span>' if attach else ""
    cnt = f' <span class="row__count">{count}</span>' if count else ""
    mark = ("Mark as read" if unread else "Mark as unread")
    return f'''<tr class="{cls}"><td class="row__check"><input type="checkbox"{chk} aria-label="Select {html.escape(subj)}"></td>
<td class="row__star"><button class="row__star-button{' row__star-button--on' if starred else ''}" aria-label="Star">{star}</button></td>
<td class="row__avatar"><span class="avatar av-{tone}">{av}</span></td>
<td class="row__participants">{who}{cnt}</td>
<td class="row__subject">{chips}<span class="row__subject-text">{html.escape(subj)}</span><span class="row__snippet"> — {html.escape(snip)}</span>{att}</td>
<td class="row__date"><span class="row__date-text">{time}</span><span class="row__hover-actions"><button class="row__hover-action" aria-label="Archive" title="Archive">{ico("archive",18)}</button><button class="row__hover-action" aria-label="Delete" title="Delete">{ico("delete",18)}</button><button class="row__hover-action" aria-label="{mark}" title="{mark}">{ico("mailOpen" if unread else "mail",18)}</button></span></td></tr>'''

def navlink(name, icon, count=None, current=False, countcls=""):
    c = f'<span class="nav__count {countcls}">{count}</span>' if count else ""
    return f'<li><a class="nav__link{" nav__link--current" if current else ""}" href="#"><span class="nav__glyph">{ico(icon)}</span><span class="nav__label">{name}</span>{c}</a></li>'

def folder(name, count=None, depth=0):
    c = f'<span class="nav__count">{count}</span>' if count else ""
    return f'<li style="--depth:{depth}"><a class="nav__link nav__link--folder" href="#"><span class="nav__label">{name}</span>{c}</a></li>'

def ibtn(cls, icon, label, size=20):
    return f'<button class="{cls}" aria-label="{label}" title="{label}">{ico(icon,size)}</button>'


def chip(name, initials, tone):
    return f'<span class="recipient-chip"><span class="avatar avatar--xs av-{tone}">{initials}</span><span class="recipient-chip__text">{name}</span><button class="recipient-chip__remove" aria-label="Remove {name}">{ico("close",14)}</button></span>'

def fmt(icon, label):
    return f'<button class="compose__format" aria-label="{label}" title="{label}">{ico(icon,18)}</button>'

def compose_window(inline, title, to_html, subject, body_html, attach=True):
    controls = (f'<button class="compose__control" aria-label="Pop out" title="Pop out">{ico("popout",18)}</button><button class="compose__control" aria-label="Close" title="Close">{ico("close",18)}</button>' if inline else
                f'<button class="compose__control" aria-label="Minimize" title="Minimize">{ico("minimize",18)}</button><button class="compose__control" aria-label="Full screen" title="Full screen">{ico("expand",18)}</button><button class="compose__control" aria-label="Close" title="Close">{ico("close",18)}</button>')
    att = f'''<ul class="compose__attachments" aria-label="Attachments"><li class="compose__attachment">{ico("pdf",16)}<span class="compose__attachment-name">headcount-q1.xlsx</span><span class="compose__attachment-size">38 KB</span><button class="compose__attachment-remove" aria-label="Remove attachment">{ico("close",14)}</button></li></ul>''' if attach else ""
    return f'''<section class="compose{' compose--inline' if inline else ''}" aria-label="{title}">
<header class="compose__titlebar"><h2 class="compose__title">{title}</h2><div class="compose__window-controls">{controls}</div></header>
<div class="compose__body">
<div class="recipient-row"><label class="recipient-row__label">To</label><div class="recipient-row__field">{to_html}<input class="recipient-row__input" aria-label="To"></div><div class="compose__reveals"><button class="compose__reveal">Cc</button><button class="compose__reveal">Bcc</button></div></div>
<label class="compose__subject-label"><span class="compose__subject-caption">Subject</span><input class="compose__subject" value="{subject}"></label>
<div class="compose__formatting" role="toolbar" aria-label="Formatting">{fmt("bullets","Bulleted list")}{fmt("numbered","Numbered list")}{fmt("quote","Quote")}<span class="compose__format-sep"></span>{fmt("indent","Indent")}{fmt("outdent","Outdent")}<span class="compose__format-sep"></span><button class="compose__format compose__format--text" aria-label="Bold"><b>B</b></button><button class="compose__format compose__format--text" aria-label="Italic"><i>I</i></button><button class="compose__format compose__format--text" aria-label="Underline"><u>U</u></button><span class="compose__format-sep"></span><button class="compose__format compose__format--select">Normal{ico("caret",16)}</button><span class="compose__format compose__format--color"><span class="compose__swatch"></span></span>{fmt("link","Link")}{fmt("clear","Clear formatting")}</div>
<div class="compose-editor"><div class="compose-editor__rich">{body_html}</div></div>
{att}
<p class="compose__status" role="status">Draft saved at 10:21 PM</p>
<div class="compose__bottombar"><button class="compose__send">Send</button><button class="compose__attach" aria-label="Attach files" title="Attach files">{ico("attach",20)}</button><button class="compose__plain" aria-pressed="false">Plain text</button><button class="compose__discard">{ico("delete",18)}<span>Discard draft</span></button></div>
</div></section>'''

NEW_BODY = "<p>Hi both,</p><p>Here is the headcount sheet for Q1. The second tab has the scope cuts I would make if we had to, in order.</p><p>Can we settle the first one on Thursday?</p><p>Karl</p>"
REPLY_BODY = "<p>Thanks Ann. I will bring the headcount sheet on Thursday, and I would drop the calendar sync work first if we have to cut anything.</p><p>Karl</p>"

def body(compose=False):
    nav = f'''<nav class="nav" aria-label="Mailbox navigation">
<button class="nav__compose"><span class="nav__compose-glyph">{ico("edit")}</span><span class="nav__compose-label">Compose</span></button>
<ul class="nav__list">{navlink("Inbox","inbox","9",True,"nav__count--unread")}{navlink("Starred","starOutline")}{navlink("Sent","send")}{navlink("Drafts","draft","2")}{navlink("All Mail","allMail")}{navlink("Spam","spam")}{navlink("Trash","delete")}</ul>
<div class="nav__folders"><h2 class="nav__heading">Folders</h2><ul class="nav__tree">{folder("Archive")}{folder("Notes")}{folder("Projects","1")}{folder("Travel Receipts")}{folder("[Gmail]")}{folder("All Mail",None,1)}{folder("Important","2,593",1)}</ul></div>
</nav>'''
    top = f'''<header class="topbar">{ibtn("topbar__menu","menu","Main menu")}<span class="topbar__wordmark">Velo</span>
<div class="searchbar"><span class="searchbar__glyph">{ico("search")}</span><input class="searchbar__input" placeholder="Search mail" aria-label="Search mail">{ibtn("searchbar__toggle","caret","Search options")}</div>
{ibtn("topbar__help","help","Keyboard shortcuts")}{ibtn("topbar__settings","settings","Settings")}<div class="topbar__account"><button class="topbar__account-button">karl@example.com</button></div></header>'''
    toolbar = f'''<div class="list-toolbar list-toolbar--selected" role="toolbar">
<div class="list-toolbar__select"><input type="checkbox" class="list-toolbar__check" checked aria-label="Select all conversations">{ibtn("list-toolbar__icon list-toolbar__select-toggle","caret","Select",20)}</div>
<span class="list-toolbar__count">2 selected</span><span class="list-toolbar__divider"></span>
{ibtn("list-toolbar__icon","archive","Archive")}{ibtn("list-toolbar__icon","spam","Report spam")}{ibtn("list-toolbar__icon","delete","Delete")}<span class="list-toolbar__divider"></span>{ibtn("list-toolbar__icon","mailOpen","Mark as read")}{ibtn("list-toolbar__icon","move","Move to")}<span class="list-toolbar__spacer"></span>{ibtn("list-toolbar__icon","close","Clear selection")}</div>'''
    rows = "\n".join(row(r) for r in ROWS)
    pag = f'<div class="pagination"><span>1–50 of 5,388</span>{ibtn("pagination__btn","chevL","Newer",20)}{ibtn("pagination__btn","chevR","Older",20)}</div>'
    listview = f'<div class="view-list">{toolbar}<table class="list" role="grid"><tbody>{rows}</tbody></table>{pag}</div>'
    acts = "".join(f'<button class="conversation__action">{ico(i,18)}<span>{l}</span></button>' for i,l in [("archive","Archive"),("spam","Report spam"),("delete","Delete"),("mail","Mark as unread"),("move","Move to")])
    msg = f'''<article class="conversation view-msg"><header class="conversation__header"><button class="conversation__back">{ico("back",18)}<span>Back</span></button><h1 class="conversation__subject">Quarterly planning notes</h1><span class="conversation__folders"><span class="conversation__folder">Projects</span></span></header>
<div class="conversation__actions">{acts}</div>
<div class="conversation__messages"><p class="conversation__divider">2 older messages</p>
<section class="conversation-message conversation-message--collapsed"><header class="conversation-message__header"><span class="avatar av-2">PS</span><span class="conversation-message__from">Priya Shah</span><span class="conversation-message__snippet">Sounds good. I will bring the headcount numbers on Thursday</span><span class="conversation-message__date">Dec 15</span></header></section>
<section class="conversation-message conversation-message--unread"><header class="conversation-message__header"><span class="avatar av-1">AL</span><span class="conversation-message__who"><span class="conversation-message__from">Ann Lee <span class="conversation-message__addr">&lt;ann@example.com&gt;</span></span><span class="conversation-message__to">to me, Priya, Marcus</span></span><span class="conversation-message__date">10:14 PM</span></header>
<div class="message-body"><div class="message-body__frame"><p>Hi all,</p><p>Attaching the draft plan for Thursday. Two things I would like from each of you before then: your headcount for Q1, and the one project you would drop if we had to cut scope.</p><p>I have kept the format short on purpose. The summary fits on the first page and the detail sits behind it, so skim the first page if you are short on time.</p><p>Thanks,<br>Ann</p></div></div>
<div class="attachments"><a class="attachments__item" href="#">{ico("pdf",18)}<span>Q1-plan-draft.pdf</span><span class="attachments__size">214 KB</span></a></div></section></div>
<div class="conversation__reply"><button class="conversation__reply-button">{ico("reply",18)}<span>Reply</span></button><button class="conversation__reply-button">{ico("replyAll",18)}<span>Reply all</span></button><button class="conversation__reply-button">{ico("forward",18)}<span>Forward</span></button></div></article>'''
    extra = ""
    if compose:
        dock = compose_window(False, "New message", chip("Priya Shah","PS",2)+chip("marcus@example.com","M",4), "Thursday planning: headcount and scope", NEW_BODY)
        extra += f'<div class="compose-dock">{dock}</div>'
        reply = compose_window(True, "Re: Quarterly planning notes", chip("Ann Lee","AL",1), "Re: Quarterly planning notes", REPLY_BODY, attach=False)
        msg = msg.replace('<div class="conversation__reply">', f'<div class="reply-inline">{reply}</div><div class="conversation__reply">',1)
        # rebuild main with the modified msg
        return f'''{SPRITE}<div class="shell">{top}<div class="shell__body">{nav}<main class="shell__main">{listview}{msg}</main></div></div>{extra}'''
    return f'''{SPRITE}<div class="shell">{top}<div class="shell__body">{nav}<main class="shell__main">{listview}{msg}</main></div></div>'''

COMMON = '''
.stage{width:1280px;height:var(--stage-h,720px);transform-origin:0 0;overflow:hidden;position:relative;line-height:1.4}
.stage,.stage *{box-sizing:border-box}
:where(.stage) :where(button,input){font:inherit;color:inherit}
:where(.stage) :where(button){cursor:pointer;border:0;background:none;padding:0;text-align:inherit}
:where(.stage) :where(a){color:inherit;text-decoration:none}
:where(.stage) :where(.icon){display:block;flex:none}
:where(.stage) :where(h1,h2,p){margin:0}
:where(.stage) :where(ul){list-style:none;margin:0;padding:0}
.shell{display:flex;flex-direction:column;height:100%}
.shell__body{display:flex;flex:1;min-height:0}
.shell__main{flex:1;min-width:0;min-height:0;overflow:hidden}
.topbar{display:flex;align-items:center}
.searchbar{display:flex;align-items:center;flex:1}
.searchbar__input{flex:1;min-width:0;border:0;outline:0;background:transparent}
.topbar__account{margin-left:auto}
.nav__link{display:flex;align-items:center}
.nav__count{margin-left:auto;font-variant-numeric:tabular-nums}
.nav__heading{font-weight:600}
.nav__link--folder{padding-left:calc(var(--depth,0) * 14px + 12px)}
.list{width:100%;border-collapse:collapse}
.row td{vertical-align:middle}
.row__avatar{display:none}
.row__subject{max-width:0;width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.row__participants{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.row__date{position:relative;white-space:nowrap;text-align:right;font-variant-numeric:tabular-nums}
.row__hover-actions{display:none;position:absolute;right:12px;top:50%;transform:translateY(-50%);gap:2px}
.row--hover .row__date-text{visibility:hidden}
.row--hover .row__hover-actions{display:inline-flex}
.row__star-button,.row__hover-action,.list-toolbar__icon,.pagination__btn{display:inline-flex;align-items:center;justify-content:center}
.row__attachment{display:inline-flex;vertical-align:middle}
.row__folders{display:inline-flex;vertical-align:middle}
.list-toolbar{display:flex;align-items:center}
.list-toolbar__select{display:flex;align-items:center}
.list-toolbar__spacer{flex:1}
.list-toolbar__divider{width:1px;height:20px}
.pagination{display:flex;align-items:center;justify-content:flex-end}
.conversation__header,.conversation__actions,.conversation__reply{display:flex;align-items:center;flex-wrap:wrap}
.conversation__back,.conversation__action,.conversation__reply-button{display:inline-flex;align-items:center}
.conversation-message__header{display:flex;align-items:center}
.conversation-message__who{display:flex;flex-direction:column}
.conversation-message__date{margin-left:auto}
.conversation-message--collapsed .conversation-message__snippet{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.attachments__item{display:inline-flex;align-items:center}
.view-msg{display:none}
.vsw{position:absolute;opacity:0;pointer-events:none}
.compose-dock,.reply-inline{display:none}
#v-compose:checked ~ .stage-wrap .compose-dock{display:block}
#v-reply:checked ~ .stage-wrap .view-list{display:none}
#v-reply:checked ~ .stage-wrap .view-msg{display:flex}
#v-reply:checked ~ .stage-wrap .reply-inline{display:block}
#v-reply:checked ~ .stage-wrap .conversation__reply,#v-reply:checked ~ .stage-wrap .conversation__header,#v-reply:checked ~ .stage-wrap .conversation__actions,#v-reply:checked ~ .stage-wrap .conversation__divider,#v-reply:checked ~ .stage-wrap .conversation-message--collapsed{display:none}
#v-msg:checked ~ .stage-wrap .view-list{display:none}
#v-msg:checked ~ .stage-wrap .view-msg{display:flex}
.vsw-bar{display:flex;gap:6px;margin:0 0 8px;font:13px/1 system-ui,sans-serif}
.vsw-bar label{padding:7px 12px;border:1px solid var(--border,#c8ccd2);border-radius:999px;cursor:pointer;color:var(--foreground,#222)}
#v-list:checked ~ .vsw-bar label[for=v-list],#v-msg:checked ~ .vsw-bar label[for=v-msg]{background:var(--foreground,#222);color:var(--background,#fff);border-color:transparent}
#v-reply:checked ~ .stage-wrap .stage{--stage-h:830px}
#v-reply:checked ~ .stage-wrap .conversation__messages{flex:none}
.stage-wrap{position:relative;overflow:hidden;border-radius:10px}
'''
SCRIPT = '''<script>
function fit(){var w=document.querySelector('.stage-wrap'),s=w.querySelector('.stage'),k=Math.min(1,w.clientWidth/1280);s.style.transform='scale('+k+')';w.style.height=(s.offsetHeight*k)+'px'}
addEventListener('resize',fit);addEventListener('load',fit);document.querySelectorAll('.vsw').forEach(function(r){r.addEventListener('change',fit)});fit();
</script>'''

def radios(msg, compose, start):
    cur = start or ("msg" if msg else "list")
    items = [("list","Inbox"),("msg","Message")] + ([("compose","Compose"),("reply","Reply")] if compose else [])
    inputs = "".join(f'<input class="vsw" type="radio" name="v" id="v-{k}"{" checked" if k==cur else ""}>' for k,_ in items)
    labels = "".join(f'<label for="v-{k}">{l}</label>' for k,l in items)
    return inputs + f'<div class="vsw-bar">{labels}</div>'

def page(title, css, msg=False, compose=False, start=None):
    return f'''<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Velo — {title}</title>
<style>{COMMON}{css}</style></head><body style="margin:0">
{radios(msg, compose, start)}
<div class="stage-wrap"><div class="stage">{body(compose)}</div></div>{SCRIPT}</body></html>'''

if __name__ == "__main__":
    import sys
    for name in ["postmark","night-desk","meadow"]:
        try:
            css = open(f"{name}.css").read()
        except FileNotFoundError:
            continue
        t = {"postmark":"Postmark","night-desk":"Night desk","meadow":"Meadow"}[name]
        c = name == "meadow"
        open(f"{name}.html","w").write(page(t, css, compose=c))
        open(f"{name}-message.html","w").write(page(t, css, True, compose=c))
        if c:
            open("meadow-compose.html","w").write(page(t, css, compose=True, start="compose"))
            open("meadow-reply.html","w").write(page(t, css, compose=True, start="reply"))
        print("wrote", name)

