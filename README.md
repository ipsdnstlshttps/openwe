# Openwe

**Привычный интернет. Без хлопот.**

Бесплатная утилита для доступа к Telegram, Discord, YouTube и другим ресурсам. Встроенный профиль настраивается при запуске. Подписка и собственный сервер для него не нужны.

## Где я живу

Openwe работает в терминале. Запустите `ow` или `openwe` и нажмите `/`, чтобы открыть список действий.

| Действие | Команда |
| --- | --- |
| Подключиться | `/connect` |
| Отключиться | `/disconnect` |
| Открыть журнал | `/logs` |
| Изменить правила | `/rules` |
| Выбрать или добавить профиль | `/profiles` |
| Открыть настройки | `/puff` |

Закрытие интерфейса через `/exit` оставляет системное подключение активным. Чтобы остановить его, выполните `/disconnect`.

## Начни с одной команды

macOS Apple Silicon и Linux x64:

```sh
curl -fsSL https://openwe.xyz/install.sh | sh
```

Windows x64, в командной строке CMD:

```cmd
curl.exe -fsSL https://openwe.xyz/install.cmd -o "%TEMP%\openwe-install.cmd" && call "%TEMP%\openwe-install.cmd"
```

Установка требует прав администратора. Скрипты загружают последний стабильный выпуск и проверяют его SHA-256. [GitHub Releases](https://github.com/ipsdnstlshttps/openwe/releases)

Для перехода на новый выпуск повторно запустите установщик Openwe. Он сохраняет настройки, правила и профили.

## Разработка

Нужен Go версии из [go.mod](go.mod). Для сборки на macOS с системным значком Пафа требуется toolchain Xcode Command Line Tools.

```sh
make build
make test
make check
```

Для локального просмотра сайта:

```sh
node site/build.mjs
python3 -m http.server 8080 --bind 127.0.0.1 --directory site/dist
```

[Предпросмотр](http://127.0.0.1:8080/) работает на вымышленных данных. Конфигурация публичных ссылок хранится в [site/release.json](site/release.json). Для Vercel укажите `site` в качестве корневого каталога проекта.

[Сборка и выпуск](docs/OPENWE_RELEASE.md) · [Сторонние компоненты](THIRD_PARTY_NOTICES.md) · [Openwe и Паф](BRAND.md)

Код Openwe распространяется по [GNU GPL-3.0](LICENSE). Сторонние компоненты сохраняют собственные условия.
