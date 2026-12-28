#pragma once

#include <KOverlayIconPlugin>

#include <QDBusConnection>
#include <QElapsedTimer>
#include <QHash>
#include <QSet>
#include <QUrl>

// SynclineOverlay shows in Dolphin where the content of each OneDrive file is:
// only online, on this computer too, always kept here, or being synchronized.
//
// It asks the running Syncline over D-Bus, a whole folder at a time, and keeps
// the answers. Dolphin calls getOverlays for every file it draws, in the thread
// that draws its windows, so that function never waits.
class SynclineOverlay : public KOverlayIconPlugin
{
    Q_OBJECT
    Q_PLUGIN_METADATA(IID "io.github.lamelapablo.syncline.overlay")

public:
    explicit SynclineOverlay(QObject *parent = nullptr);

    QStringList getOverlays(const QUrl &url) override;

private Q_SLOTS:
    void filesChanged(const QStringList &folders);

private:
    struct Folder {
        QHash<QString, QString> states; // by file name; empty if unknown
        QElapsedTimer updated;          // since the last answer
    };

    void ask(const QString &path);
    void update(const QString &path, const QHash<QString, QString> &states);
    void started();
    void stopped();

    const QString m_root; // where OneDrive is mounted
    QDBusConnection m_bus;
    QHash<QString, Folder> m_folders; // by path on the drive, such as "/Docs"
    QSet<QString> m_asked;            // folders whose answer is on its way
    QSet<QString> m_askAgain;         // those that changed meanwhile
};
