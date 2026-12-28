#include "overlay.h"

#include <QDBusMessage>
#include <QDBusPendingCallWatcher>
#include <QDBusPendingReply>
#include <QDBusServiceWatcher>
#include <QDir>

using namespace Qt::StringLiterals;

namespace
{
const QString service = u"io.github.lamelapablo.Syncline1"_s; // also its interface
const QString object = u"/io/github/lamelapablo/Syncline1"_s;

// How long an answer is used without asking again. The service announces most
// changes, but not that a folder lost its last file that was only online.
constexpr qint64 maxAge = 5000; // milliseconds

QStringList overlays(const QString &state)
{
    if (state == "online"_L1 || state == "local"_L1 || state == "always"_L1 || state == "syncing"_L1) {
        return {u":/syncline/icons/%1.svg"_s.arg(state)};
    }
    return {};
}
}

SynclineOverlay::SynclineOverlay(QObject *parent)
    : KOverlayIconPlugin(parent)
    , m_root(QDir::homePath() + "/OneDrive"_L1)
    , m_bus(QDBusConnection::sessionBus())
{
    Q_INIT_RESOURCE(syncline);
    m_bus.connect(service, object, service, u"FilesChanged"_s, this, SLOT(filesChanged(QStringList)));
    auto watcher = new QDBusServiceWatcher(service, m_bus, QDBusServiceWatcher::WatchForOwnerChange, this);
    connect(watcher, &QDBusServiceWatcher::serviceRegistered, this, &SynclineOverlay::started);
    connect(watcher, &QDBusServiceWatcher::serviceUnregistered, this, &SynclineOverlay::stopped);
}

QStringList SynclineOverlay::getOverlays(const QUrl &url)
{
    if (!url.isLocalFile()) {
        return {};
    }
    const QString path = url.adjusted(QUrl::StripTrailingSlash).toLocalFile();
    if (!path.startsWith(m_root + u'/')) {
        return {};
    }
    const qsizetype slash = path.lastIndexOf(u'/');
    const QString name = path.mid(slash + 1);
    QString folderPath = path.mid(m_root.size(), slash - m_root.size());
    if (folderPath.isEmpty()) {
        folderPath = u"/"_s;
    }

    Folder &folder = m_folders[folderPath];
    const auto state = folder.states.constFind(name);
    const bool known = state != folder.states.constEnd();
    const QString current = known ? *state : QString();
    if (!known) {
        folder.states.insert(name, QString()); // so that update tells Dolphin
    }
    if (!known || !folder.updated.isValid() || folder.updated.hasExpired(maxAge)) {
        ask(folderPath);
    }
    return overlays(current);
}

// ask requests the states of a folder. The answer goes to update.
void SynclineOverlay::ask(const QString &path)
{
    if (m_asked.contains(path)) {
        return;
    }
    m_asked.insert(path);
    QDBusMessage call = QDBusMessage::createMethodCall(service, object, service, u"Files"_s);
    call << path;
    call.setAutoStartService(false);
    auto watcher = new QDBusPendingCallWatcher(m_bus.asyncCall(call), this);
    connect(watcher, &QDBusPendingCallWatcher::finished, this, [this, path, watcher] {
        watcher->deleteLater();
        m_asked.remove(path);
        QHash<QString, QString> states; // stays empty after an error: no icons
        const QDBusMessage reply = watcher->reply();
        if (reply.type() == QDBusMessage::ReplyMessage) {
            const auto answer = qdbus_cast<QMap<QString, QString>>(reply.arguments().value(0));
            for (auto it = answer.cbegin(); it != answer.cend(); ++it) {
                states.insert(it.key(), it.value());
            }
        }
        update(path, states);
        if (m_askAgain.remove(path)) {
            ask(path);
        }
    });
}

// update stores the states of a folder and tells Dolphin what is different.
void SynclineOverlay::update(const QString &path, const QHash<QString, QString> &states)
{
    const QHash<QString, QString> old = m_folders.value(path).states;
    Folder &folder = m_folders[path];
    folder.states = states;
    folder.updated.start();

    const QString prefix = m_root + (path == "/"_L1 ? path : path + u'/');
    for (auto it = old.cbegin(); it != old.cend(); ++it) {
        const QString now = states.value(it.key());
        if (now.isEmpty()) {
            folder.states.insert(it.key(), QString()); // still on screen, maybe
        }
        if (now != it.value()) {
            Q_EMIT overlaysChanged(QUrl::fromLocalFile(prefix + it.key()), overlays(now));
        }
    }
}

void SynclineOverlay::filesChanged(const QStringList &folders)
{
    for (const QString &path : folders) {
        if (!m_folders.contains(path)) {
            continue; // never shown
        }
        if (m_asked.contains(path)) {
            m_askAgain.insert(path); // the answer on its way may be too old
        } else {
            ask(path);
        }
    }
}

void SynclineOverlay::started()
{
    filesChanged(m_folders.keys());
}

void SynclineOverlay::stopped()
{
    const QStringList paths = m_folders.keys();
    for (const QString &path : paths) {
        update(path, {});
    }
}
