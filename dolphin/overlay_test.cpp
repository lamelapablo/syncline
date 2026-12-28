#include "overlay.h"

#include <KPluginFactory>
#include <KPluginMetaData>
#include <QDBusError>
#include <QDBusMessage>
#include <QDBusMetaType>
#include <QDir>
#include <QPluginLoader>
#include <QSignalSpy>
#include <QTest>

using States = QMap<QString, QString>;
Q_DECLARE_METATYPE(States)

const QString name = QStringLiteral("io.github.lamelapablo.Syncline1");
const QString objectPath = QStringLiteral("/io/github/lamelapablo/Syncline1");

// Service stands in for the running Syncline.
class Service : public QObject
{
    Q_OBJECT
    Q_CLASSINFO("D-Bus Interface", "io.github.lamelapablo.Syncline1")

public:
    QMap<QString, States> folders;
    QStringList calls;

public Q_SLOTS:
    States Files(const QString &path, const QDBusMessage &message)
    {
        calls << path;
        if (!folders.contains(path)) {
            message.setDelayedReply(true);
            QDBusConnection(QStringLiteral("service")).send(message.createErrorReply(name + QStringLiteral(".Error.NotFound"), path));
        }
        return folders.value(path);
    }

Q_SIGNALS:
    void FilesChanged(const QStringList &folders);
};

// The plugin is loaded as Dolphin does it, from the file given by PLUGIN.
class OverlayTest : public QObject
{
    Q_OBJECT

    Service m_service;
    QDBusConnection m_bus = QDBusConnection::connectToBus(QDBusConnection::SessionBus, QStringLiteral("service"));
    std::unique_ptr<KOverlayIconPlugin> m_plugin;
    QMap<QString, QString> m_shown; // what Dolphin would draw, by path

    QUrl url(const QString &path) { return QUrl::fromLocalFile(QDir::homePath() + QStringLiteral("/OneDrive") + path); }

    static QString icon(const QStringList &overlays)
    {
        return overlays.isEmpty() ? QString() : overlays.first().section(QLatin1Char('/'), -1).section(QLatin1Char('.'), 0, 0);
    }

    // draw does what Dolphin does with a file that becomes visible.
    void draw(const QString &path) { m_shown[path] = icon(m_plugin->getOverlays(url(path))); }

private Q_SLOTS:
    void init()
    {
        qDBusRegisterMetaType<States>();
        m_service.calls.clear();
        m_service.folders = {
            {QStringLiteral("/"), {{QStringLiteral("Año 1"), QStringLiteral("online")}, {QStringLiteral("a#1.txt"), QStringLiteral("local")}, {QStringLiteral("kept"), QStringLiteral("always")}}},
            {QStringLiteral("/Año 1"), {{QStringLiteral("b.txt"), QStringLiteral("syncing")}}},
        };
        QVERIFY(m_bus.registerObject(objectPath, &m_service, QDBusConnection::ExportAllSlots | QDBusConnection::ExportAllSignals));
        QVERIFY(m_bus.registerService(name));
        QPluginLoader loader(qEnvironmentVariable("PLUGIN"));
        m_plugin.reset(qobject_cast<KOverlayIconPlugin *>(loader.instance()));
        QVERIFY2(m_plugin, qPrintable(loader.errorString()));
        m_shown.clear();
        connect(m_plugin.get(), &KOverlayIconPlugin::overlaysChanged, this, [this](const QUrl &u, const QStringList &overlays) {
            const QString path = u.toLocalFile().mid((QDir::homePath() + QStringLiteral("/OneDrive")).size());
            m_shown[path] = icon(overlays);
        });
    }

    void cleanup()
    {
        m_plugin.reset();
        m_bus.unregisterService(name);
        m_bus.unregisterObject(objectPath);
    }

    void showsStates()
    {
        draw(QStringLiteral("/Año 1"));
        draw(QStringLiteral("/a#1.txt"));
        draw(QStringLiteral("/kept"));
        draw(QStringLiteral("/Año 1/b.txt"));
        QCOMPARE(m_shown[QStringLiteral("/a#1.txt")], QString()); // it must not wait for the answer
        QTRY_COMPARE(m_shown[QStringLiteral("/Año 1")], QStringLiteral("online"));
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("local"));
        QTRY_COMPARE(m_shown[QStringLiteral("/kept")], QStringLiteral("always"));
        QTRY_COMPARE(m_shown[QStringLiteral("/Año 1/b.txt")], QStringLiteral("syncing"));
        QCOMPARE(m_service.calls.size(), 2); // once per folder, not per file

        draw(QStringLiteral("/a#1.txt")); // known by now
        QCOMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("local"));
        QVERIFY(QFile::exists(m_plugin->getOverlays(url(QStringLiteral("/a#1.txt"))).value(0)));
    }

    void followsChanges()
    {
        draw(QStringLiteral("/a#1.txt"));
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("local"));
        m_service.folders[QStringLiteral("/")][QStringLiteral("a#1.txt")] = QStringLiteral("online");
        Q_EMIT m_service.FilesChanged({QStringLiteral("/"), QStringLiteral("/never shown")});
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("online"));
        QCOMPARE(m_service.calls, QStringList({QStringLiteral("/"), QStringLiteral("/")}));
    }

    void noticesNewFiles()
    {
        draw(QStringLiteral("/a#1.txt"));
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("local"));
        m_service.folders[QStringLiteral("/")][QStringLiteral("new")] = QStringLiteral("syncing");
        draw(QStringLiteral("/new"));
        QTRY_COMPARE(m_shown[QStringLiteral("/new")], QStringLiteral("syncing"));
    }

    void followsTheService()
    {
        draw(QStringLiteral("/a#1.txt"));
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("local"));
        m_bus.unregisterService(name);
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QString());
        m_service.folders[QStringLiteral("/")][QStringLiteral("a#1.txt")] = QStringLiteral("online");
        QVERIFY(m_bus.registerService(name));
        QTRY_COMPARE(m_shown[QStringLiteral("/a#1.txt")], QStringLiteral("online"));
    }

    void leavesOtherFilesAlone()
    {
        for (const QString &u : {QStringLiteral("file:///etc/passwd"), QStringLiteral("smb://host/OneDrive/a"),
                                 QUrl::fromLocalFile(QDir::homePath() + QStringLiteral("/OneDrive2/a")).toString(),
                                 QUrl::fromLocalFile(QDir::homePath() + QStringLiteral("/OneDrive")).toString()}) {
            QCOMPARE(m_plugin->getOverlays(QUrl(u)), QStringList());
        }
        draw(QStringLiteral("/gone/x")); // the service does not know this folder
        QTRY_COMPARE(m_service.calls, QStringList({QStringLiteral("/gone")}));
        QTest::qWait(50);
        QCOMPARE(m_shown[QStringLiteral("/gone/x")], QString());
    }
};

QTEST_GUILESS_MAIN(OverlayTest)
#include "overlay_test.moc"
