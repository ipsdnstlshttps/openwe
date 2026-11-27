# Сторонние компоненты Openwe

Эти компоненты распространяются на собственных условиях. Непосредственные и косвенные зависимости Go зафиксированы в [go.mod](go.mod) и [go.sum](go.sum). См. файлы лицензий и уведомлений конкретных версий в источниках модулей.

| Компонент | Использование | Источник условий |
| --- | --- | --- |
| Xray-core 26.11.9 | Отдельный исполняемый файл в установщиках | [Исходный код и релиз](https://github.com/XTLS/Xray-core/releases/tag/v26.11.9), MPL-2.0 |
| Wintun | Неизменённая DLL из пакета Xray для Windows | [Wintun](https://www.wintun.net/), Prebuilt Binaries License из архива Xray (`LICENSE-Wintun`) |
| Inter | Локальные шрифты сайта | [SIL Open Font License 1.1](site/assets/inter-LICENSE.txt) |
| Font Awesome Free 6.7.2 | SVG-иконки платформ в HTML | [CC BY 4.0 для иконок](https://fontawesome.com/license/free), Fonticons, Inc. |
| SolverNA / warp-xray-generator | Код и материалы использованы с разрешения автора SolverNA. Источник реализации подготовки профиля WARP | [Исходный проект](https://github.com/SolverNA/warp-xray-generator) |

Перед выпуском установщиков вложите применимые оригинальные уведомления и тексты лицензий и укажите доступный источник соответствующих версий кода. Сохраняйте текст лицензии Wintun рядом с распространяемой DLL.

## Модули Go в сборке приложения

- **MIT** — chzyer/readline, aymanbagabas/go-osc52/v2, charmbracelet/bubbles, charmbracelet/bubbletea, charmbracelet/colorprofile, charmbracelet/lipgloss, charmbracelet/x/ansi, charmbracelet/x/cellbuf, charmbracelet/x/term, erikgeiser/coninput, lucasb-eyer/go-colorful, mattn/go-isatty, mattn/go-localereader, mattn/go-runewidth, muesli/ansi, muesli/cancelreader, muesli/termenv, rivo/uniseg, xo/terminfo. У go-localereader v0.0.1 лицензия указана в README модуля.
- **BSD-3-Clause** — golang.org/x/sys и golang.org/x/text. В модуле x/text есть дополнительные уведомления о данных Unicode. При сборке учитывайте уведомления, относящиеся к включённым данным.

Пакетный аудит исходных материалов и комплектность уведомлений для конкретного бинарного выпуска проверяются отдельно.
