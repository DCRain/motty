#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <shlobj.h>
#include <shlwapi.h>
#include <shobjidl.h>
#include <wrl/client.h>
#include <new>
#include <string>

using Microsoft::WRL::ComPtr;

// Keep these two identities synchronized with AppxManifest.xml.
constexpr CLSID folderCommand = {0x36d890d3, 0xd50e, 0x4121, {0x92, 0x65, 0xe8, 0xca, 0x64, 0xa2, 0x79, 0x51}};
constexpr CLSID desktopCommand = {0x788133be, 0xce3f, 0x4447, {0xbc, 0xae, 0x88, 0x35, 0xa2, 0xd7, 0x54, 0xd6}};
static volatile LONG objects;

static HRESULT folderPath(IShellItem* item, PWSTR* path) {
    SFGAOF attributes{};
    constexpr SFGAOF required = SFGAO_FOLDER | SFGAO_FILESYSTEM;
    HRESULT hr = item->GetAttributes(required, &attributes);
    if (FAILED(hr) || (attributes & required) != required) return E_INVALIDARG;
    return item->GetDisplayName(SIGDN_FILESYSPATH, path);
}

static std::wstring quote(const std::wstring& argument) {
    // Directory names cannot contain quotes. Escape trailing backslashes
    // before the closing quote, including the slash in a drive root.
    std::wstring result = L"\"" + argument;
    for (auto it = argument.rbegin(); it != argument.rend() && *it == L'\\'; ++it) result += L'\\';
    return result + L'"';
}

static HRESULT installedProgram(PWSTR program, DWORD bytes) noexcept {
    auto error = RegGetValueW(HKEY_CURRENT_USER, L"Software\\Motty\\ExplorerCommand",
                              L"Program", RRF_RT_REG_SZ, nullptr, program, &bytes);
    if (error != ERROR_SUCCESS) return HRESULT_FROM_WIN32(error);
    return PathIsRelativeW(program) ? E_INVALIDARG : S_OK;
}

static HRESULT launch(PCWSTR directory) {
    wchar_t program[32768];
    HRESULT hr = installedProgram(program, sizeof(program));
    if (FAILED(hr)) return hr;
    std::wstring args = quote(program) + L" " + quote(directory);
    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    PROCESS_INFORMATION process{};
    if (!CreateProcessW(program, args.data(), nullptr, nullptr, FALSE, 0,
                        nullptr, nullptr, &startup, &process)) {
        return HRESULT_FROM_WIN32(GetLastError());
    }
    CloseHandle(process.hThread);
    CloseHandle(process.hProcess);
    return S_OK;
}

class Command final : public IExplorerCommand, public IObjectWithSite {
public:
    explicit Command(bool desktop) : desktop_(desktop) { InterlockedIncrement(&objects); }
    ~Command() { InterlockedDecrement(&objects); }
    IFACEMETHODIMP QueryInterface(REFIID iid, void** out) noexcept override {
        *out = nullptr;
        if (iid == IID_IUnknown || iid == __uuidof(IExplorerCommand)) *out = static_cast<IExplorerCommand*>(this);
        else if (iid == __uuidof(IObjectWithSite)) *out = static_cast<IObjectWithSite*>(this);
        else return E_NOINTERFACE;
        AddRef();
        return S_OK;
    }
    IFACEMETHODIMP_(ULONG) AddRef() noexcept override { return InterlockedIncrement(&refs_); }
    IFACEMETHODIMP_(ULONG) Release() noexcept override {
        ULONG refs = InterlockedDecrement(&refs_);
        if (!refs) delete this;
        return refs;
    }
    IFACEMETHODIMP SetSite(IUnknown* site) noexcept override { site_ = site; return S_OK; }
    IFACEMETHODIMP GetSite(REFIID iid, void** out) noexcept override {
        *out = nullptr;
        return site_ ? site_->QueryInterface(iid, out) : E_FAIL;
    }
    IFACEMETHODIMP GetTitle(IShellItemArray*, LPWSTR* out) noexcept override {
        PCWSTR title = PRIMARYLANGID(GetUserDefaultUILanguage()) == LANG_CHINESE
            ? L"\u5728 Motty \u4e2d\u6253\u5f00\u7ec8\u7aef" : L"Open in Motty";
        return SHStrDupW(title, out);
    }
    IFACEMETHODIMP GetIcon(IShellItemArray*, LPWSTR* out) noexcept override {
        *out = nullptr;
        wchar_t location[32768];
        HRESULT hr = installedProgram(location, sizeof(location));
        if (FAILED(hr)) return hr;
        const auto length = wcslen(location);
        if (length + 3 > _countof(location)) return HRESULT_FROM_WIN32(ERROR_INSUFFICIENT_BUFFER);
        location[length] = L',';
        location[length + 1] = L'0';
        location[length + 2] = L'\0';
        return SHStrDupW(location, out);
    }
    IFACEMETHODIMP GetToolTip(IShellItemArray*, LPWSTR* out) noexcept override { *out = nullptr; return E_NOTIMPL; }
    IFACEMETHODIMP GetCanonicalName(GUID* out) noexcept override { *out = folderCommand; return S_OK; }
    IFACEMETHODIMP GetFlags(EXPCMDFLAGS* out) noexcept override { *out = ECF_DEFAULT; return S_OK; }
    IFACEMETHODIMP EnumSubCommands(IEnumExplorerCommand** out) noexcept override { *out = nullptr; return E_NOTIMPL; }

    IFACEMETHODIMP GetState(IShellItemArray* items, BOOL slow, EXPCMDSTATE* out) noexcept override {
        *out = ECS_HIDDEN;
        if (!slow) return E_PENDING;
        PWSTR path = nullptr;
        if (SUCCEEDED(resolve(items, &path))) *out = ECS_ENABLED;
        CoTaskMemFree(path);
        return S_OK;
    }
    IFACEMETHODIMP Invoke(IShellItemArray* items, IBindCtx*) noexcept override {
        PWSTR path = nullptr;
        HRESULT hr = resolve(items, &path);
        if (SUCCEEDED(hr)) {
            try { hr = launch(path); }
            catch (const std::bad_alloc&) { hr = E_OUTOFMEMORY; }
        }
        CoTaskMemFree(path);
        return hr;
    }

private:
    HRESULT resolve(IShellItemArray* items, PWSTR* path) noexcept {
        DWORD count = 0;
        if (items && FAILED(items->GetCount(&count))) return E_INVALIDARG;
        if (count > 1) return E_INVALIDARG;
        if (desktop_) return SHGetKnownFolderPath(FOLDERID_Desktop, 0, nullptr, path);
        ComPtr<IShellItem> item;
        if (count == 1) {
            HRESULT hr = items->GetItemAt(0, &item);
            return FAILED(hr) ? hr : folderPath(item.Get(), path);
        }
        ComPtr<IServiceProvider> services;
        ComPtr<IShellBrowser> browser;
        ComPtr<IShellView> view;
        ComPtr<IFolderView> folder;
        if (!site_ || FAILED(site_.As(&services))) return E_INVALIDARG;
        if (FAILED(services->QueryService(SID_SFolderView, IID_PPV_ARGS(&folder)))) {
            if (FAILED(services->QueryService(SID_STopLevelBrowser, IID_PPV_ARGS(&browser))) ||
                FAILED(browser->QueryActiveShellView(&view)) || FAILED(view.As(&folder))) return E_INVALIDARG;
        }
        HRESULT hr = folder->GetFolder(IID_PPV_ARGS(&item));
        return FAILED(hr) ? hr : folderPath(item.Get(), path);
    }
    volatile LONG refs_ = 1;
    bool desktop_;
    ComPtr<IUnknown> site_;
};

class Factory final : public IClassFactory {
public:
    explicit Factory(bool desktop) : desktop_(desktop) { InterlockedIncrement(&objects); }
    ~Factory() { InterlockedDecrement(&objects); }
    IFACEMETHODIMP QueryInterface(REFIID iid, void** out) noexcept override {
        *out = nullptr;
        if (iid != IID_IUnknown && iid != IID_IClassFactory) return E_NOINTERFACE;
        *out = static_cast<IClassFactory*>(this);
        AddRef();
        return S_OK;
    }
    IFACEMETHODIMP_(ULONG) AddRef() noexcept override { return InterlockedIncrement(&refs_); }
    IFACEMETHODIMP_(ULONG) Release() noexcept override {
        ULONG refs = InterlockedDecrement(&refs_);
        if (!refs) delete this;
        return refs;
    }
    IFACEMETHODIMP CreateInstance(IUnknown* outer, REFIID iid, void** out) noexcept override {
        *out = nullptr;
        if (outer) return CLASS_E_NOAGGREGATION;
        auto command = new (std::nothrow) Command(desktop_);
        if (!command) return E_OUTOFMEMORY;
        HRESULT hr = command->QueryInterface(iid, out);
        command->Release();
        return hr;
    }
    IFACEMETHODIMP LockServer(BOOL lock) noexcept override {
        if (lock) InterlockedIncrement(&objects);
        else InterlockedDecrement(&objects);
        return S_OK;
    }
private:
    volatile LONG refs_ = 1;
    bool desktop_;
};

STDAPI DllGetClassObject(REFCLSID clsid, REFIID iid, void** out) {
    *out = nullptr;
    if (clsid != folderCommand && clsid != desktopCommand) return CLASS_E_CLASSNOTAVAILABLE;
    auto factory = new (std::nothrow) Factory(clsid == desktopCommand);
    if (!factory) return E_OUTOFMEMORY;
    HRESULT hr = factory->QueryInterface(iid, out);
    factory->Release();
    return hr;
}

STDAPI DllCanUnloadNow() {
    return InterlockedCompareExchange(&objects, 0, 0) ? S_FALSE : S_OK;
}
